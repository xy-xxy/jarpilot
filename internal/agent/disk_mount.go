package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"jarpilot/internal/proto"
)

const (
	diskMinimumSize  = 64 << 20
	diskDirLimit     = 500
	diskQuickTimeout = 20 * time.Second
	diskMkfsTimeout  = 30 * time.Minute
)

// Filesystems the Agent mounts, and the ones it can create.
var (
	diskMountable = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true}
	diskMkfs      = map[string][]string{
		"xfs": {"mkfs.xfs", "-q"},
		// -F: a whole disk without partitions otherwise asks for confirmation.
		// The Agent has established that the device is blank before this runs.
		"ext4": {"mkfs.ext4", "-q", "-F"},
	}
	diskDeviceRe = regexp.MustCompile(`^[A-Za-z0-9!._-]+$`)
)

// diskTool runs the system's own disk programs. Paths and the runner are fields
// so that tests can stand in for a Linux host.
type diskTool struct {
	run       func(timeout time.Duration, name string, args ...string) (string, error)
	lookPath  func(string) (string, error)
	exclusive func(device string) error
	usage     func(path string) (used, available uint64, ok bool)
	fstab     string
	mountinfo string
	root      string // prefix of every mount point and browsed directory
	mu        sync.Mutex
}

func runDiskCommand(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stderr boundedOutput
	stderr.limit = 4 << 10
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s 超时", filepath.Base(name))
	}
	if err != nil {
		detail := strings.TrimSpace(stderr.buf.String())
		if detail == "" {
			detail = err.Error()
		}
		return string(out), fmt.Errorf("%s: %s", filepath.Base(name), detail)
	}
	return string(out), nil
}

var lsblkPair = regexp.MustCompile(`([A-Z:_-]+)="((?:[^"\\]|\\.)*)"`)

func parseLsblk(out string) []map[string]string {
	var rows []map[string]string
	for _, line := range strings.Split(out, "\n") {
		row := map[string]string{}
		for _, m := range lsblkPair.FindAllStringSubmatch(line, -1) {
			// Newer lsblk writes MAJ_MIN, older MAJ:MIN.
			row[strings.ReplaceAll(m[1], "_", ":")] = unescapeHex(m[2])
		}
		if row["KNAME"] != "" {
			rows = append(rows, row)
		}
	}
	return rows
}

var hexEscape = regexp.MustCompile(`\\x[0-9a-fA-F]{2}`)

func unescapeHex(s string) string {
	return hexEscape.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.ParseUint(m[2:], 16, 8)
		return string([]byte{byte(n)})
	})
}

var octalEscape = regexp.MustCompile(`\\[0-7]{3}`)

func unescapeOctal(s string) string {
	return octalEscape.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.ParseUint(m[1:], 8, 8)
		return string([]byte{byte(n)})
	})
}

// mountPoints maps device numbers ("8:1") and source paths to mount points.
func (d *diskTool) mountPoints() (byDevice map[string]string, points map[string]string, err error) {
	data, err := os.ReadFile(d.mountinfo)
	if err != nil {
		return nil, nil, err
	}
	byDevice, points = map[string]string{}, map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		f, g := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		point, source := unescapeOctal(f[4]), unescapeOctal(g[1])
		points[point] = source
		for _, key := range []string{f[2], source} {
			// The first mount of a device is the one users know it by.
			if _, seen := byDevice[key]; !seen {
				byDevice[key] = point
			}
		}
	}
	return byDevice, points, nil
}

type fstabEntry struct{ spec, point string }

func (d *diskTool) fstabEntries() ([]fstabEntry, error) {
	data, err := os.ReadFile(d.fstab)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []fstabEntry
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		entries = append(entries, fstabEntry{strings.ReplaceAll(unescapeOctal(f[0]), `"`, ""), unescapeOctal(f[1])})
	}
	return entries, nil
}

// List describes every disk, partition and mapped device, and what the Agent
// offers to do with it.
func (d *diskTool) List() (*proto.DiskListResult, error) {
	out, err := d.run(diskQuickTimeout, "lsblk", "-b", "-P", "-o", "KNAME,PKNAME,TYPE,MAJ:MIN,SIZE,RO,FSTYPE,LABEL,UUID,MOUNTPOINT,MODEL")
	if err != nil {
		return nil, fmt.Errorf("读取磁盘失败: %w", err)
	}
	byDevice, _, err := d.mountPoints()
	if err != nil {
		return nil, fmt.Errorf("读取挂载信息失败: %w", err)
	}
	entries, err := d.fstabEntries()
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", d.fstab, err)
	}
	rows := parseLsblk(out)
	children := map[string]int{}
	for _, row := range rows {
		if row["PKNAME"] != "" {
			children[row["PKNAME"]]++
		}
	}
	result := &proto.DiskListResult{Supported: true, Volumes: []proto.DiskVolume{}}
	for _, name := range []string{"xfs", "ext4"} {
		if _, err := d.lookPath(diskMkfs[name][0]); err == nil {
			result.Filesystems = append(result.Filesystems, name)
		}
	}
	seen := map[string]bool{}
	for _, row := range rows {
		name := row["KNAME"]
		if row["TYPE"] == "rom" || row["TYPE"] == "loop" || strings.HasPrefix(name, "zram") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "fd") || seen[name] {
			// A mapped device appears once per parent.
			continue
		}
		seen[name] = true
		size, _ := strconv.ParseUint(row["SIZE"], 10, 64)
		v := proto.DiskVolume{
			Name: name, Device: "/dev/" + strings.ReplaceAll(name, "!", "/"), Parent: row["PKNAME"], Type: row["TYPE"],
			Size: size, Model: strings.TrimSpace(row["MODEL"]), FSType: row["FSTYPE"], Label: row["LABEL"], UUID: row["UUID"],
		}
		v.MountPoint = byDevice[v.Device]
		if v.MountPoint == "" {
			v.MountPoint = byDevice[row["MAJ:MIN"]]
		}
		if v.MountPoint == "" {
			v.MountPoint = row["MOUNTPOINT"]
		}
		for _, entry := range entries {
			if v.UUID != "" && entry.spec == "UUID="+v.UUID || v.Label != "" && entry.spec == "LABEL="+v.Label || entry.spec == v.Device || v.MountPoint != "" && entry.point == v.MountPoint {
				v.Persistent, v.ConfiguredPoint = true, entry.point
			}
		}
		if v.MountPoint != "" && strings.HasPrefix(v.MountPoint, "/") {
			if used, available, ok := d.usage(v.MountPoint); ok {
				v.Used, v.Available = used, available
			}
		}
		v.Action, v.Blocked = d.classify(v, row["RO"] == "1", children[name] > 0, len(result.Filesystems) > 0)
		result.Volumes = append(result.Volumes, v)
	}
	result.Suggested = d.suggestions(entries)
	return result, nil
}

func (d *diskTool) classify(v proto.DiskVolume, readOnly, hasChildren, canFormat bool) (action, blocked string) {
	switch {
	case v.MountPoint == "[SWAP]" || v.FSType == "swap":
		return "", "交换分区"
	case v.MountPoint != "":
		if !v.Persistent && v.UUID != "" && diskMountable[v.FSType] && v.MountPoint != "/" && strings.HasPrefix(v.MountPoint, "/") {
			return "persist", ""
		}
		return "", ""
	case hasChildren:
		return "", ""
	case readOnly:
		return "", "只读设备"
	case v.Size < diskMinimumSize:
		return "", "容量过小，通常是引导或扩展分区"
	case !diskDeviceRe.MatchString(v.Name):
		return "", "设备名无法识别"
	case diskMountable[v.FSType]:
		if v.UUID == "" {
			return "", "文件系统没有 UUID"
		}
		return "mount", ""
	case v.FSType != "":
		if label := map[string]string{"LVM2_member": "LVM 物理卷", "linux_raid_member": "软 RAID 成员", "crypto_LUKS": "加密卷", "zfs_member": "ZFS 成员", "mpath_member": "多路径成员"}[v.FSType]; label != "" {
			return "", label + "，请在机器上管理"
		}
		return "", "不支持自动挂载 " + v.FSType + " 文件系统"
	case v.Type != "disk" && v.Type != "part":
		return "", "没有文件系统，请在机器上管理"
	case !canFormat:
		return "", "机器上没有 mkfs.xfs 或 mkfs.ext4，无法格式化"
	}
	if err := d.blank(v.Device); err != nil {
		return "", err.Error()
	}
	return "format", ""
}

// blank fails unless the device carries no known signature at all.
func (d *diskTool) blank(device string) error {
	out, err := d.run(diskQuickTimeout, "wipefs", "-n", device)
	if err != nil {
		return fmt.Errorf("无法确认是空盘：%w", err)
	}
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return errors.New("存在分区表或数据签名，为避免覆盖数据不提供格式化")
		}
	}
	return nil
}

// suggestions offers conventional mount points that are still free.
func (d *diskTool) suggestions(entries []fstabEntry) []string {
	used := map[string]bool{}
	for _, entry := range entries {
		used[entry.point] = true
	}
	var out []string
	for _, candidate := range []string{"/data", "/data1", "/data2", "/opt/data", "/mnt/data"} {
		if !used[candidate] && d.mountPointError(candidate) == nil {
			out = append(out, candidate)
		}
	}
	return out
}

// mountPointError accepts a path that does not exist or is an empty directory
// outside system locations, reached without symbolic links.
func (d *diskTool) mountPointError(point string) error {
	if !strings.HasPrefix(point, "/") || path.Clean(point) != point || point == "/" {
		return errors.New("挂载目录必须是规范的绝对路径")
	}
	if len(point) > 200 || strings.IndexFunc(point, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`\"'#`, r)
	}) >= 0 {
		return errors.New("挂载目录不能包含空格、引号、反斜杠或 #")
	}
	for _, system := range []string{"/proc", "/sys", "/dev", "/run", "/boot", "/etc", "/bin", "/sbin", "/lib", "/lib64", "/usr"} {
		if point == system || strings.HasPrefix(point, system+"/") && !strings.HasPrefix(point, "/usr/local/") {
			return fmt.Errorf("不能挂载到系统目录 %s", system)
		}
	}
	current := "/"
	for _, part := range strings.Split(strings.TrimPrefix(point, "/"), "/") {
		current = path.Join(current, part)
		info, err := os.Lstat(filepath.Join(d.root, current))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s 是符号链接，请改用实际目录", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s 不是目录", current)
		}
	}
	empty, err := emptyDirectory(filepath.Join(d.root, point))
	if err != nil {
		return err
	}
	if !empty {
		return errors.New("目录不是空的，挂载后原有文件会被遮住；请选择空目录或新目录")
	}
	if _, points, err := d.mountPoints(); err != nil {
		return err
	} else if _, mounted := points[point]; mounted {
		return errors.New("该目录已经是挂载点")
	}
	return nil
}

func emptyDirectory(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

// Dirs lists the subdirectories of a directory for choosing a mount point.
func (d *diskTool) Dirs(point string) (*proto.DiskDirsResult, error) {
	if point == "" {
		point = "/"
	}
	if !strings.HasPrefix(point, "/") || path.Clean(point) != point {
		return nil, errors.New("目录必须是规范的绝对路径")
	}
	entries, err := os.ReadDir(filepath.Join(d.root, point))
	if err != nil {
		return nil, fmt.Errorf("读取目录失败: %w", err)
	}
	_, points, err := d.mountPoints()
	if err != nil {
		return nil, err
	}
	result := &proto.DiskDirsResult{Path: point, Dirs: []proto.DiskDir{}}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "lost+found" {
			continue
		}
		if len(result.Dirs) == diskDirLimit {
			result.Truncated = true
			break
		}
		full := path.Join(point, entry.Name())
		item := proto.DiskDir{Name: entry.Name(), Path: full}
		if _, mounted := points[full]; mounted {
			item.Mounted = true
		} else if err := d.mountPointError(full); err == nil {
			item.Usable = true
		} else {
			item.Reason = err.Error()
		}
		result.Dirs = append(result.Dirs, item)
	}
	sort.Slice(result.Dirs, func(i, j int) bool { return result.Dirs[i].Name < result.Dirs[j].Name })
	if err := d.mountPointError(point); err != nil {
		result.Reason = err.Error()
	} else {
		result.Usable = true
	}
	return result, nil
}

// Mount formats (blank devices only), mounts and records one volume. The
// request names the volume as the caller saw it; any difference is refused.
func (d *diskTool) Mount(p proto.DiskMountPayload) (*proto.DiskMountResult, error) {
	if !d.mu.TryLock() {
		return nil, errors.New("正在进行另一项磁盘操作，请稍候")
	}
	defer d.mu.Unlock()
	list, err := d.List()
	if err != nil {
		return nil, err
	}
	var v *proto.DiskVolume
	for i := range list.Volumes {
		if list.Volumes[i].Device == p.Device {
			v = &list.Volumes[i]
		}
	}
	if v == nil {
		return nil, fmt.Errorf("没有找到磁盘 %s", p.Device)
	}
	if v.Size != p.Size || v.UUID != p.UUID {
		return nil, errors.New("磁盘状态已变化，请刷新后重新确认")
	}
	if v.Action != p.Action || v.Action == "" {
		if v.Blocked != "" {
			return nil, fmt.Errorf("%s 不能执行此操作：%s", v.Device, v.Blocked)
		}
		return nil, errors.New("磁盘状态已变化，请刷新后重新确认")
	}
	if v.Action == "persist" {
		warning, err := d.persist(v.UUID, v.FSType, v.MountPoint)
		if err != nil {
			return nil, err
		}
		return &proto.DiskMountResult{Device: v.Device, MountPoint: v.MountPoint, FSType: v.FSType, UUID: v.UUID, Persistent: true, Warning: warning}, nil
	}
	if err := d.mountPointError(p.MountPoint); err != nil {
		return nil, err
	}
	entries, err := d.fstabEntries()
	if err != nil {
		return nil, err
	}
	if v.Persistent && v.ConfiguredPoint != p.MountPoint {
		return nil, fmt.Errorf("%s 中已将该磁盘配置到 %s，请挂载到这个目录", d.fstab, v.ConfiguredPoint)
	}
	for _, entry := range entries {
		if entry.point == p.MountPoint && !v.Persistent {
			return nil, fmt.Errorf("%s 已为目录 %s 配置了其它设备", d.fstab, p.MountPoint)
		}
	}
	// Fails while the kernel uses the device: mounted elsewhere, RAID, LVM, swap.
	if err := d.exclusive(v.Device); err != nil {
		return nil, fmt.Errorf("%s 正在被系统使用: %w", v.Device, err)
	}
	fstype, uuid := v.FSType, v.UUID
	if v.Action == "format" {
		if fstype, uuid, err = d.format(v, p, list.Filesystems); err != nil {
			return nil, err
		}
	}
	target := filepath.Join(d.root, p.MountPoint)
	created := !exists(target)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return nil, fmt.Errorf("创建挂载目录失败: %w", err)
	}
	if _, err := d.run(2*time.Minute, "mount", "-t", fstype, v.Device, p.MountPoint); err != nil {
		if created {
			_ = os.Remove(target)
		}
		return nil, fmt.Errorf("挂载失败: %w", err)
	}
	if _, points, err := d.mountPoints(); err != nil {
		return nil, err
	} else if _, ok := points[p.MountPoint]; !ok {
		return nil, errors.New("挂载命令已执行，但系统中没有看到该挂载点，请在机器上检查")
	}
	result := &proto.DiskMountResult{Device: v.Device, MountPoint: p.MountPoint, FSType: fstype, UUID: uuid, Formatted: v.Action == "format"}
	if v.Persistent {
		result.Persistent = true
	} else if p.Persistent {
		warning, err := d.persist(uuid, fstype, p.MountPoint)
		if err != nil {
			result.Warning = "已挂载，但没有写入开机自动挂载：" + err.Error()
		} else {
			result.Persistent, result.Warning = true, warning
		}
	}
	return result, nil
}

func (d *diskTool) format(v *proto.DiskVolume, p proto.DiskMountPayload, available []string) (fstype, uuid string, err error) {
	if p.Confirm != v.Name {
		return "", "", fmt.Errorf("请输入设备名 %s 确认格式化", v.Name)
	}
	ok := false
	for _, name := range available {
		ok = ok || name == p.FSType
	}
	if !ok {
		return "", "", errors.New("请选择机器支持的文件系统")
	}
	// Checked by List as well; repeated directly before the only step that
	// destroys data.
	if err := d.blank(v.Device); err != nil {
		return "", "", err
	}
	command := append(append([]string{}, diskMkfs[p.FSType]...), v.Device)
	if _, err := d.run(diskMkfsTimeout, command[0], command[1:]...); err != nil {
		return "", "", fmt.Errorf("格式化失败: %w", err)
	}
	_, _ = d.run(diskQuickTimeout, "udevadm", "settle", "--timeout=10")
	out, err := d.run(diskQuickTimeout, "blkid", "-p", "-s", "UUID", "-o", "value", v.Device)
	if uuid = strings.TrimSpace(out); err != nil || uuid == "" {
		return "", "", fmt.Errorf("格式化完成，但读取 UUID 失败: %v", err)
	}
	return p.FSType, uuid, nil
}

// persist appends one line to fstab, after saving a copy. nofail keeps a
// missing disk from stopping the boot.
func (d *diskTool) persist(uuid, fstype, point string) (warning string, err error) {
	entries, err := d.fstabEntries()
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.spec == "UUID="+uuid || entry.point == point {
			return "", fmt.Errorf("%s 中已有该设备或目录的配置", d.fstab)
		}
	}
	data, err := os.ReadFile(d.fstab)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	backup := fmt.Sprintf("%s.jarpilot-%s.bak", d.fstab, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(backup, data, 0o644); err != nil {
		return "", fmt.Errorf("备份 %s 失败: %w", d.fstab, err)
	}
	pass := "0"
	if strings.HasPrefix(fstype, "ext") {
		pass = "2"
	}
	line := fmt.Sprintf("UUID=%s %s %s defaults,nofail 0 %s\n", uuid, point, fstype, pass)
	if len(data) > 0 && data[len(data)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(d.fstab, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(line)
	if e := f.Sync(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		// The system itself must read the line back as intended.
		var out string
		out, err = d.run(diskQuickTimeout, "findmnt", "--fstab", "-n", "-o", "TARGET", "--source", "UUID="+uuid)
		if err == nil && strings.TrimSpace(out) != point {
			err = fmt.Errorf("系统读到的挂载目录是 %q", strings.TrimSpace(out))
		}
	}
	if err != nil {
		_ = os.Truncate(d.fstab, int64(len(data)))
		return "", fmt.Errorf("写入 %s 失败，已恢复原内容: %w", d.fstab, err)
	}
	if _, err := d.run(diskQuickTimeout, "systemctl", "daemon-reload"); err != nil {
		warning = "已写入开机自动挂载；通知 systemd 重新读取失败，重启后生效"
	}
	return warning, nil
}

func (c *Connector) diskTool() (*diskTool, string) {
	diskOnce.Do(func() { diskHost, diskUnsupported = newDiskTool() })
	return diskHost, diskUnsupported
}

var (
	diskOnce        sync.Once
	diskHost        *diskTool
	diskUnsupported string
)
