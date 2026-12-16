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
	diskReformatMkfs = map[string][]string{
		// -f: overwrite an existing filesystem only after explicit reformat confirmation.
		"xfs":  {"mkfs.xfs", "-f", "-q"},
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
	protectMu sync.RWMutex
	protected []string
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

type mountEntry struct {
	majMin string
	root   string
	point  string
	source string
	ro     bool
}

func hasMountOpt(csv, opt string) bool {
	for _, item := range strings.Split(csv, ",") {
		if item == opt {
			return true
		}
	}
	return false
}

func (d *diskTool) mountInfo() (mounts []mountEntry, byDevice map[string]string, points map[string]string, err error) {
	data, err := os.ReadFile(d.mountinfo)
	if err != nil {
		return nil, nil, nil, err
	}
	byDevice, points = map[string]string{}, map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		f, g := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		fsRoot := unescapeOctal(f[3])
		point, source := unescapeOctal(f[4]), unescapeOctal(g[1])
		ro := (len(f) >= 6 && hasMountOpt(f[5], "ro")) || (len(g) >= 3 && hasMountOpt(g[2], "ro"))
		mounts = append(mounts, mountEntry{
			majMin: f[2],
			root:   fsRoot,
			point:  point,
			source: source,
			ro:     ro,
		})
		points[point] = source
		for _, key := range []string{f[2], source} {
			// The first mount of a device is the one users know it by.
			if _, seen := byDevice[key]; !seen {
				byDevice[key] = point
			}
		}
	}
	return mounts, byDevice, points, nil
}

// mountPoints maps device numbers ("8:1") and source paths to mount points.
func (d *diskTool) mountPoints() (byDevice map[string]string, points map[string]string, err error) {
	_, byDevice, points, err = d.mountInfo()
	return byDevice, points, err
}

func (d *diskTool) addProtected(paths ...string) {
	var candidates []string
	for _, raw := range paths {
		if raw == "" {
			continue
		}
		if norm := d.normalizeVirtualPath(raw); norm != "" {
			candidates = append(candidates, norm)
		}
		if realPath, err := filepath.EvalSymlinks(raw); err == nil && realPath != raw {
			if norm := d.normalizeVirtualPath(realPath); norm != "" {
				candidates = append(candidates, norm)
			}
		}
	}
	if len(candidates) == 0 {
		return
	}
	d.protectMu.Lock()
	defer d.protectMu.Unlock()
	for _, c := range candidates {
		if !containsString(d.protected, c) {
			d.protected = append(d.protected, c)
		}
	}
}

func (d *diskTool) protectedPaths() []string {
	d.protectMu.RLock()
	defer d.protectMu.RUnlock()
	if len(d.protected) == 0 {
		return nil
	}
	out := make([]string, len(d.protected))
	copy(out, d.protected)
	return out
}

func (d *diskTool) normalizeVirtualPath(p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if d.root != "" && d.root != "/" {
		rootClean := filepath.Clean(d.root)
		if clean == rootClean {
			return "/"
		}
		if strings.HasPrefix(clean, rootClean+string(filepath.Separator)) {
			clean = strings.TrimPrefix(clean, rootClean)
		}
	}
	slash := path.Clean(filepath.ToSlash(clean))
	if !strings.HasPrefix(slash, "/") {
		return ""
	}
	return slash
}

func longestMountPrefix(target string, points map[string]string) string {
	if !strings.HasPrefix(target, "/") {
		return ""
	}
	best := "/"
	for mp := range points {
		if !strings.HasPrefix(mp, "/") || mp == "/" {
			continue
		}
		if target == mp || strings.HasPrefix(target, mp+"/") {
			if len(mp) > len(best) {
				best = mp
			}
		}
	}
	return best
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

type fstabEntry struct{ spec, point string }

func stripMatchingQuotes(s string) string {
	for len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		s = s[1 : len(s)-1]
	}
	return s
}

func normalizeFstabSpec(raw string) string {
	s := stripMatchingQuotes(unescapeOctal(raw))
	if k, val, ok := strings.Cut(s, "="); ok {
		s = k + "=" + stripMatchingQuotes(val)
	}
	return s
}

func parseFstabLine(line string) (fstabEntry, bool) {
	f := strings.Fields(line)
	if len(f) < 2 || strings.HasPrefix(f[0], "#") {
		return fstabEntry{}, false
	}
	point := unescapeOctal(f[1])
	if strings.HasPrefix(point, "/") {
		point = path.Clean(point)
	}
	return fstabEntry{
		spec:  normalizeFstabSpec(f[0]),
		point: point,
	}, true
}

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
		if entry, ok := parseFstabLine(line); ok {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// resolveDevPath follows symlinks under /dev within d.root (such as
// /dev/mapper/<vg>-<lv> or /dev/disk/by-*) back to the canonical /dev/<kname>.
func (d *diskTool) resolveDevPath(devPath string) (string, string) {
	curr := path.Clean(devPath)
	if !strings.HasPrefix(curr, "/dev/") {
		return "", ""
	}
	for hop := 0; hop < 16; hop++ {
		parts := strings.Split(strings.TrimPrefix(curr, "/"), "/")
		prefix := "/"
		jumped := false
		for i, part := range parts {
			prefix = path.Join(prefix, part)
			hostPrefix := filepath.Join(d.root, strings.TrimPrefix(prefix, "/"))
			info, err := os.Lstat(hostPrefix)
			if err != nil {
				break
			}
			if info.Mode()&os.ModeSymlink != 0 {
				link, err := os.Readlink(hostPrefix)
				if err != nil {
					return "", ""
				}
				linkSlash := filepath.ToSlash(link)
				var nextPrefix string
				if strings.HasPrefix(linkSlash, "/") {
					if d.root != "" && d.root != "/" {
						rootSlash := path.Clean(filepath.ToSlash(filepath.Clean(d.root)))
						if strings.HasPrefix(linkSlash, rootSlash+"/") {
							linkSlash = strings.TrimPrefix(linkSlash, rootSlash)
						}
					}
					nextPrefix = path.Clean(linkSlash)
				} else {
					nextPrefix = path.Clean(path.Join(path.Dir(prefix), linkSlash))
				}
				rest := strings.Join(parts[i+1:], "/")
				if rest != "" {
					curr = path.Clean(path.Join(nextPrefix, rest))
				} else {
					curr = nextPrefix
				}
				if !strings.HasPrefix(curr, "/dev/") {
					return "", ""
				}
				jumped = true
				break
			}
		}
		if !jumped {
			return curr, filepath.Join(d.root, strings.TrimPrefix(curr, "/"))
		}
	}
	return "", ""
}

func (d *diskTool) sameDevicePath(specPath, volDevice string) bool {
	if !strings.HasPrefix(specPath, "/dev/") || !strings.HasPrefix(volDevice, "/dev/") {
		return false
	}
	if path.Clean(specPath) == path.Clean(volDevice) {
		return true
	}
	vSpec, hSpec := d.resolveDevPath(specPath)
	vVol, hVol := d.resolveDevPath(volDevice)
	if vSpec != "" && vSpec == vVol {
		return true
	}
	if hSpec != "" && hVol != "" {
		if st1, err1 := os.Stat(hSpec); err1 == nil {
			if st2, err2 := os.Stat(hVol); err2 == nil && os.SameFile(st1, st2) {
				return true
			}
		}
	}
	return false
}

func specMatchesUUID(spec, uuid string) bool {
	if uuid == "" {
		return false
	}
	if spec == "UUID="+uuid {
		return true
	}
	if strings.HasPrefix(spec, "/dev/disk/by-uuid/") {
		return unescapeHex(strings.TrimPrefix(spec, "/dev/disk/by-uuid/")) == uuid
	}
	return false
}

// entryMatchesVolume identifies fstab lines strictly by device identity (never
// by mount point alone), supporting UUID, LABEL, PARTUUID, PARTLABEL, /dev/mapper/*
// and /dev/disk/by-* symlinks.
func (d *diskTool) entryMatchesVolume(entry fstabEntry, v *proto.DiskVolume) bool {
	spec := entry.spec
	if specMatchesUUID(spec, v.UUID) {
		return true
	}
	if v.Label != "" {
		if spec == "LABEL="+v.Label {
			return true
		}
		if strings.HasPrefix(spec, "/dev/disk/by-label/") && unescapeHex(strings.TrimPrefix(spec, "/dev/disk/by-label/")) == v.Label {
			return true
		}
	}
	var devCandidates []string
	switch {
	case strings.HasPrefix(spec, "/dev/"):
		devCandidates = append(devCandidates, spec)
	case strings.HasPrefix(spec, "PARTUUID="):
		val := strings.TrimPrefix(spec, "PARTUUID=")
		if val != "" && !strings.Contains(val, "/") {
			devCandidates = append(devCandidates, "/dev/disk/by-partuuid/"+val)
		}
	case strings.HasPrefix(spec, "PARTLABEL="):
		val := strings.TrimPrefix(spec, "PARTLABEL=")
		if val != "" && !strings.Contains(val, "/") {
			devCandidates = append(devCandidates, "/dev/disk/by-partlabel/"+val)
			if escaped := strings.ReplaceAll(val, " ", `\x20`); escaped != val {
				devCandidates = append(devCandidates, "/dev/disk/by-partlabel/"+escaped)
			}
		}
	case strings.HasPrefix(spec, "LABEL="):
		val := strings.TrimPrefix(spec, "LABEL=")
		if val != "" && !strings.Contains(val, "/") {
			devCandidates = append(devCandidates, "/dev/disk/by-label/"+val)
			if escaped := strings.ReplaceAll(val, " ", `\x20`); escaped != val {
				devCandidates = append(devCandidates, "/dev/disk/by-label/"+escaped)
			}
		}
	case strings.HasPrefix(spec, "UUID="):
		val := strings.TrimPrefix(spec, "UUID=")
		if val != "" && !strings.Contains(val, "/") {
			devCandidates = append(devCandidates, "/dev/disk/by-uuid/"+val)
		}
	}
	for _, candidate := range devCandidates {
		if d.sameDevicePath(candidate, v.Device) {
			return true
		}
	}
	return false
}

type volumeMeta struct {
	blockRO      bool
	hasChildren  bool
	layeredMount bool
	subMount     string
	hostsAgent   bool
}

// List describes every disk, partition and mapped device, and what the Agent
// offers to do with it.
func (d *diskTool) List() (*proto.DiskListResult, error) {
	result, _, _, err := d.listWithMeta()
	return result, err
}

func (d *diskTool) listWithMeta() (*proto.DiskListResult, map[string]volumeMeta, []fstabEntry, error) {
	out, err := d.run(diskQuickTimeout, "lsblk", "-b", "-P", "-o", "KNAME,PKNAME,TYPE,MAJ:MIN,SIZE,RO,FSTYPE,LABEL,UUID,MOUNTPOINT,MODEL")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("读取磁盘失败: %w", err)
	}
	mounts, byDevice, points, err := d.mountInfo()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("读取挂载信息失败: %w", err)
	}
	entries, err := d.fstabEntries()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("读取 %s 失败: %w", d.fstab, err)
	}
	pointCount := map[string]int{}
	for _, m := range mounts {
		pointCount[m.point]++
	}
	agentMounts := map[string]bool{}
	for _, p := range d.protectedPaths() {
		if mp := longestMountPrefix(p, points); mp != "" && mp != "/" {
			agentMounts[mp] = true
		}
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
	metas := map[string]volumeMeta{}
	seen := map[string]bool{}
	for _, row := range rows {
		name := row["KNAME"]
		if row["TYPE"] == "rom" || row["TYPE"] == "loop" || strings.HasPrefix(name, "zram") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "fd") || seen[name] {
			// A mapped device appears once per parent.
			continue
		}
		seen[name] = true
		size, _ := strconv.ParseUint(row["SIZE"], 10, 64)
		majMin := row["MAJ:MIN"]
		v := proto.DiskVolume{
			Name: name, Device: "/dev/" + strings.ReplaceAll(name, "!", "/"), Parent: row["PKNAME"], Type: row["TYPE"],
			Size: size, Model: strings.TrimSpace(row["MODEL"]), FSType: row["FSTYPE"], Label: row["LABEL"], UUID: row["UUID"],
		}
		v.MountPoint = byDevice[v.Device]
		if v.MountPoint == "" {
			v.MountPoint = byDevice[majMin]
		}
		matchCount := 0
		subrootBind := false
		for _, m := range mounts {
			if m.source == v.Device || d.sameDevicePath(m.source, v.Device) || (majMin != "" && majMin != "0:0" && m.majMin == majMin) {
				if v.MountPoint == "" {
					v.MountPoint = m.point
				}
				matchCount++
				if m.root != "" && m.root != "/" {
					subrootBind = true
				}
				if m.point == v.MountPoint {
					v.MountReadOnly = m.ro
				}
			}
		}
		if v.MountPoint == "" {
			v.MountPoint = row["MOUNTPOINT"]
		}
		subMount := ""
		if v.MountPoint != "" && v.MountPoint != "/" && strings.HasPrefix(v.MountPoint, "/") {
			prefix := v.MountPoint + "/"
			for mp := range points {
				if strings.HasPrefix(mp, prefix) {
					if subMount == "" || len(mp) < len(subMount) || (len(mp) == len(subMount) && mp < subMount) {
						subMount = mp
					}
				}
			}
		}
		for _, entry := range entries {
			if d.entryMatchesVolume(entry, &v) {
				v.Persistent, v.ConfiguredPoint = true, entry.point
			}
		}
		if v.MountPoint != "" && strings.HasPrefix(v.MountPoint, "/") {
			if used, available, ok := d.usage(v.MountPoint); ok {
				v.Used, v.Available = used, available
			}
		}
		meta := volumeMeta{
			blockRO:      row["RO"] == "1",
			hasChildren:  children[name] > 0,
			layeredMount: matchCount > 1 || subrootBind || (v.MountPoint != "" && pointCount[v.MountPoint] > 1),
			subMount:     subMount,
			hostsAgent:   v.MountPoint != "" && agentMounts[v.MountPoint],
		}
		v.Action, v.Actions, v.Blocked = d.classify(v, meta, len(result.Filesystems) > 0)
		metas[v.Device] = meta
		result.Volumes = append(result.Volumes, v)
	}
	result.Suggested = d.suggestions(entries)
	return result, metas, entries, nil
}

func systemMountPoint(point string) string {
	for _, system := range []string{"/proc", "/sys", "/dev", "/run", "/boot", "/etc", "/bin", "/sbin", "/lib", "/lib64", "/usr"} {
		if point == system || strings.HasPrefix(point, system+"/") && !strings.HasPrefix(point, "/usr/local/") {
			return system
		}
	}
	if point == "/var" {
		return "/var"
	}
	for _, varSys := range []string{"/var/run", "/var/lock", "/var/log"} {
		if point == varSys || strings.HasPrefix(point, varSys+"/") {
			return varSys
		}
	}
	return ""
}

func (d *diskTool) classify(v proto.DiskVolume, meta volumeMeta, canFormat bool) (action string, actions []string, blocked string) {
	switch {
	case v.MountPoint == "[SWAP]" || v.FSType == "swap":
		return "", nil, "交换分区"
	case v.MountPoint != "":
		if v.MountPoint == "/" || !strings.HasPrefix(v.MountPoint, "/") {
			return "", nil, ""
		}
		if systemMountPoint(v.MountPoint) != "" {
			return "", nil, ""
		}
		if meta.layeredMount {
			return "", nil, "该设备或目录存在多层挂载，请在机器上管理"
		}
		if !diskDeviceRe.MatchString(v.Name) || !diskMountable[v.FSType] || v.UUID == "" {
			return "", nil, ""
		}
		if !v.Persistent {
			action = "persist"
		}
		actions = []string{"remount"}
		if meta.subMount == "" && !meta.hostsAgent {
			actions = append(actions, "unmount")
			if !meta.blockRO && !meta.hasChildren && canFormat {
				actions = append(actions, "reformat")
			}
		}
		if !v.Persistent {
			actions = append(actions, "persist")
		}
		return action, actions, ""
	case meta.hasChildren:
		return "", nil, ""
	case meta.blockRO:
		return "", nil, "只读设备"
	case v.Size < diskMinimumSize:
		return "", nil, "容量过小，通常是引导或扩展分区"
	case !diskDeviceRe.MatchString(v.Name):
		return "", nil, "设备名无法识别"
	case diskMountable[v.FSType]:
		if v.UUID == "" {
			return "", nil, "文件系统没有 UUID"
		}
		return "mount", nil, ""
	case v.FSType != "":
		if label := map[string]string{"LVM2_member": "LVM 物理卷", "linux_raid_member": "软 RAID 成员", "crypto_LUKS": "加密卷", "zfs_member": "ZFS 成员", "mpath_member": "多路径成员"}[v.FSType]; label != "" {
			return "", nil, label + "，请在机器上管理"
		}
		return "", nil, "不支持自动挂载 " + v.FSType + " 文件系统"
	case v.Type != "disk" && v.Type != "part":
		return "", nil, "没有文件系统，请在机器上管理"
	case !canFormat:
		return "", nil, "机器上没有 mkfs.xfs 或 mkfs.ext4，无法格式化"
	}
	if err := d.blank(v.Device); err != nil {
		return "", nil, err.Error()
	}
	return "format", nil, ""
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

func (d *diskTool) mountPointBaseError(point string) error {
	if !strings.HasPrefix(point, "/") || path.Clean(point) != point || point == "/" {
		return errors.New("挂载目录必须是规范的绝对路径")
	}
	if len(point) > 200 || strings.IndexFunc(point, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`\"'#`, r)
	}) >= 0 {
		return errors.New("挂载目录不能包含空格、引号、反斜杠或 #")
	}
	if system := systemMountPoint(point); system != "" {
		return fmt.Errorf("不能挂载到系统目录 %s", system)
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
	return nil
}

// mountPointError accepts a path that does not exist or is an empty directory
// outside system locations, reached without symbolic links.
func (d *diskTool) mountPointError(point string) error {
	if err := d.mountPointBaseError(point); err != nil {
		return err
	}
	target := filepath.Join(d.root, point)
	if _, err := os.Lstat(target); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	empty, err := emptyDirectory(target)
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

func (d *diskTool) mkdirAllTracked(point string) ([]string, error) {
	var created []string
	current := "/"
	for _, part := range strings.Split(strings.TrimPrefix(point, "/"), "/") {
		if part == "" {
			continue
		}
		current = path.Join(current, part)
		hostDir := filepath.Join(d.root, strings.TrimPrefix(current, "/"))
		if info, err := os.Lstat(hostDir); err == nil {
			if !info.IsDir() {
				removeCreatedDirs(created)
				return nil, fmt.Errorf("%s 不是目录", current)
			}
			continue
		} else if !os.IsNotExist(err) {
			removeCreatedDirs(created)
			return nil, err
		}
		if err := os.Mkdir(hostDir, 0o755); err != nil {
			removeCreatedDirs(created)
			return nil, err
		}
		created = append(created, hostDir)
	}
	return created, nil
}

func removeCreatedDirs(created []string) {
	for i := len(created) - 1; i >= 0; i-- {
		_ = os.Remove(created[i])
	}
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

// Mount formats, mounts, remounts, unmounts or records one volume. The
// request names the volume as the caller saw it; any difference is refused.
func (d *diskTool) Mount(p proto.DiskMountPayload) (*proto.DiskMountResult, error) {
	if !d.mu.TryLock() {
		return nil, errors.New("正在进行另一项磁盘操作，请稍候")
	}
	defer d.mu.Unlock()
	list, metas, entries, err := d.listWithMeta()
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
	meta := metas[v.Device]
	if v.MountPoint != "" && (p.Action == "unmount" || p.Action == "reformat" || (p.Action == "remount" && p.MountPoint != v.MountPoint)) {
		if meta.hostsAgent {
			return nil, fmt.Errorf("JarPilot Agent 运行在 %s 下，不能卸载、移动或格式化该挂载盘", v.MountPoint)
		}
		if meta.subMount != "" {
			return nil, fmt.Errorf("包含子挂载点 %s，请先卸载子挂载点", meta.subMount)
		}
	}
	allowed := p.Action != "" && (v.Action == p.Action || containsString(v.Actions, p.Action))
	if !allowed {
		if v.Blocked != "" {
			return nil, fmt.Errorf("%s 不能执行此操作：%s", v.Device, v.Blocked)
		}
		return nil, errors.New("磁盘状态已变化，请刷新后重新确认")
	}
	switch p.Action {
	case "persist":
		if err := d.mountPointBaseError(v.MountPoint); err != nil {
			return nil, err
		}
		warning, err := d.persist(v.UUID, v.FSType, v.MountPoint)
		if err != nil {
			return nil, err
		}
		return &proto.DiskMountResult{Device: v.Device, MountPoint: v.MountPoint, FSType: v.FSType, UUID: v.UUID, Persistent: true, Warning: warning}, nil
	case "unmount":
		return d.unmountVolume(v, p)
	case "remount":
		return d.remountVolume(v, meta, entries, p)
	case "reformat":
		return d.reformatVolume(v, entries, p, list.Filesystems)
	}
	if err := d.mountPointError(p.MountPoint); err != nil {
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
	if p.Action == "format" {
		if fstype, uuid, err = d.format(v, p, list.Filesystems); err != nil {
			return nil, err
		}
	}
	createdDirs, err := d.mkdirAllTracked(p.MountPoint)
	if err != nil {
		return nil, fmt.Errorf("创建挂载目录失败: %w", err)
	}
	if _, err := d.run(2*time.Minute, "mount", "-t", fstype, v.Device, p.MountPoint); err != nil {
		removeCreatedDirs(createdDirs)
		return nil, fmt.Errorf("挂载失败: %w", err)
	}
	if _, points, err := d.mountPoints(); err != nil {
		return nil, err
	} else if _, ok := points[p.MountPoint]; !ok {
		removeCreatedDirs(createdDirs)
		return nil, errors.New("挂载命令已执行，但系统中没有看到该挂载点，请在机器上检查")
	}
	result := &proto.DiskMountResult{Device: v.Device, MountPoint: p.MountPoint, FSType: fstype, UUID: uuid, Formatted: p.Action == "format"}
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

func (d *diskTool) checkFstabConflict(entries []fstabEntry, v *proto.DiskVolume, targetPoint string) error {
	for _, entry := range entries {
		if entry.point == targetPoint && !d.entryMatchesVolume(entry, v) {
			return fmt.Errorf("%s 已为目录 %s 配置了其它设备", d.fstab, targetPoint)
		}
	}
	return nil
}

func (d *diskTool) rollbackMount(v *proto.DiskVolume, oldPoint string) error {
	args := []string{"-t", v.FSType}
	if v.MountReadOnly {
		args = append(args, "-o", "ro")
	}
	args = append(args, v.Device, oldPoint)
	if _, err := d.run(2*time.Minute, "mount", args...); err != nil {
		return err
	}
	if _, points, err := d.mountPoints(); err != nil {
		return err
	} else if _, ok := points[oldPoint]; !ok {
		return fmt.Errorf("系统中没有看到挂载点 %s", oldPoint)
	}
	return nil
}

func (d *diskTool) unmountAt(point string) error {
	if _, err := d.run(2*time.Minute, "umount", point); err != nil {
		return err
	}
	if _, points, err := d.mountPoints(); err != nil {
		return err
	} else if _, ok := points[point]; ok {
		return fmt.Errorf("卸载命令已执行，但系统中仍看到挂载点 %s，请在机器上检查", point)
	}
	return nil
}

func (d *diskTool) unmountVolume(v *proto.DiskVolume, p proto.DiskMountPayload) (*proto.DiskMountResult, error) {
	oldPoint := v.MountPoint
	if err := d.unmountAt(oldPoint); err != nil {
		return nil, fmt.Errorf("卸载 %s 失败: %w", oldPoint, err)
	}
	result := &proto.DiskMountResult{
		Device:        v.Device,
		MountPoint:    "",
		PreviousPoint: oldPoint,
		FSType:        v.FSType,
		UUID:          v.UUID,
		Unmounted:     true,
		Persistent:    v.Persistent,
	}
	if !p.Persistent {
		if _, warning, err := d.syncFstab(v, v.UUID, v.FSType, "", false); err != nil {
			result.Warning = "已卸载，但未能移除开机自动挂载：" + err.Error()
		} else {
			result.Persistent = false
			result.Warning = warning
		}
	}
	return result, nil
}

func (d *diskTool) remountVolume(v *proto.DiskVolume, meta volumeMeta, entries []fstabEntry, p proto.DiskMountPayload) (*proto.DiskMountResult, error) {
	oldPoint := v.MountPoint
	if p.MountPoint == oldPoint {
		if p.Persistent {
			if err := d.mountPointBaseError(oldPoint); err != nil {
				return nil, err
			}
		}
		if err := d.checkFstabConflict(entries, v, oldPoint); err != nil {
			return nil, err
		}
		opt := "remount,rw"
		if meta.blockRO {
			opt = "remount"
		}
		if _, err := d.run(2*time.Minute, "mount", "-o", opt, oldPoint); err != nil {
			return nil, fmt.Errorf("重新挂载失败: %w", err)
		}
		result := &proto.DiskMountResult{
			Device:        v.Device,
			MountPoint:    oldPoint,
			PreviousPoint: oldPoint,
			FSType:        v.FSType,
			UUID:          v.UUID,
			Persistent:    v.Persistent,
		}
		if _, warning, err := d.syncFstab(v, v.UUID, v.FSType, oldPoint, p.Persistent); err != nil {
			if p.Persistent {
				result.Warning = "已重新挂载，但没有写入开机自动挂载：" + err.Error()
			} else {
				result.Warning = "已重新挂载，但未能移除开机自动挂载：" + err.Error()
			}
		} else {
			result.Persistent = p.Persistent
			result.Warning = warning
		}
		return result, nil
	}

	if strings.HasPrefix(p.MountPoint, oldPoint+"/") {
		return nil, fmt.Errorf("新挂载目录不能位于当前挂载目录 %s 内部", oldPoint)
	}
	if err := d.mountPointError(p.MountPoint); err != nil {
		return nil, err
	}
	if err := d.checkFstabConflict(entries, v, p.MountPoint); err != nil {
		return nil, err
	}
	if err := d.unmountAt(oldPoint); err != nil {
		return nil, fmt.Errorf("卸载原目录 %s 失败: %w", oldPoint, err)
	}
	createdDirs, err := d.mkdirAllTracked(p.MountPoint)
	if err != nil {
		if rbErr := d.rollbackMount(v, oldPoint); rbErr != nil {
			return nil, fmt.Errorf("创建挂载目录失败（%v），且回滚挂回 %s 失败：%w", err, oldPoint, rbErr)
		}
		return nil, fmt.Errorf("创建挂载目录失败（已自动挂回原目录 %s）: %w", oldPoint, err)
	}
	_, mountErr := d.run(2*time.Minute, "mount", "-t", v.FSType, v.Device, p.MountPoint)
	if mountErr == nil {
		if _, points, err := d.mountPoints(); err != nil {
			mountErr = err
		} else if _, ok := points[p.MountPoint]; !ok {
			mountErr = errors.New("挂载命令已执行，但系统中没有看到该挂载点，请在机器上检查")
		}
	}
	if mountErr != nil {
		removeCreatedDirs(createdDirs)
		if rbErr := d.rollbackMount(v, oldPoint); rbErr != nil {
			return nil, fmt.Errorf("挂载到 %s 失败（%v），且回滚挂回 %s 失败：%w", p.MountPoint, mountErr, oldPoint, rbErr)
		}
		return nil, fmt.Errorf("挂载到 %s 失败（已自动挂回原目录 %s）: %w", p.MountPoint, oldPoint, mountErr)
	}
	result := &proto.DiskMountResult{
		Device:        v.Device,
		MountPoint:    p.MountPoint,
		PreviousPoint: oldPoint,
		FSType:        v.FSType,
		UUID:          v.UUID,
		Persistent:    v.Persistent,
	}
	if _, warning, err := d.syncFstab(v, v.UUID, v.FSType, p.MountPoint, p.Persistent); err != nil {
		if p.Persistent {
			result.Persistent = false
			result.Warning = "已改挂到新目录，但更新开机自动挂载失败：" + err.Error()
		} else {
			result.Warning = "已改挂到新目录，但移除开机自动挂载失败：" + err.Error()
		}
	} else {
		result.Persistent = p.Persistent
		result.Warning = warning
	}
	return result, nil
}

func (d *diskTool) cleanupStaleFstabOnReformatFailure(v *proto.DiskVolume) string {
	changed, _, err := d.syncFstab(v, "", "", "", false)
	if err != nil {
		return fmt.Sprintf("（警告：移除原 /etc/fstab 中的失效开机挂载配置失败：%v，重启机器前请检查 /etc/fstab）", err)
	}
	if changed {
		return "（原 /etc/fstab 中的开机挂载配置已备份并移除，避免失效 UUID 影响机器重启）"
	}
	return ""
}

func (d *diskTool) reformatVolume(v *proto.DiskVolume, entries []fstabEntry, p proto.DiskMountPayload, available []string) (*proto.DiskMountResult, error) {
	if p.Confirm != v.Name {
		return nil, fmt.Errorf("请输入设备名 %s 确认格式化", v.Name)
	}
	if !containsString(available, p.FSType) {
		return nil, errors.New("请选择机器支持的文件系统")
	}
	oldPoint := v.MountPoint
	if p.MountPoint != oldPoint {
		if strings.HasPrefix(p.MountPoint, oldPoint+"/") {
			return nil, fmt.Errorf("新挂载目录不能位于当前挂载目录 %s 内部", oldPoint)
		}
		if err := d.mountPointError(p.MountPoint); err != nil {
			return nil, err
		}
	} else {
		if err := d.mountPointBaseError(p.MountPoint); err != nil {
			return nil, err
		}
	}
	if err := d.checkFstabConflict(entries, v, p.MountPoint); err != nil {
		return nil, err
	}
	if err := d.unmountAt(oldPoint); err != nil {
		return nil, fmt.Errorf("卸载原目录 %s 失败，未执行格式化: %w", oldPoint, err)
	}
	if err := d.exclusive(v.Device); err != nil {
		if rbErr := d.rollbackMount(v, oldPoint); rbErr != nil {
			return nil, fmt.Errorf("%s 正在被系统使用（%v），且回滚挂回 %s 失败：%w", v.Device, err, oldPoint, rbErr)
		}
		return nil, fmt.Errorf("%s 正在被系统使用（已自动挂回原目录 %s，未执行格式化）: %w", v.Device, oldPoint, err)
	}
	if err := d.mountPointError(p.MountPoint); err != nil {
		if rbErr := d.rollbackMount(v, oldPoint); rbErr != nil {
			return nil, fmt.Errorf("目标挂载目录不可用（%v），且回滚挂回 %s 失败：%w", err, oldPoint, rbErr)
		}
		return nil, fmt.Errorf("目标挂载目录不可用（已自动挂回原目录 %s，未执行格式化）: %w", oldPoint, err)
	}
	// Create target directories before mkfs so any directory error rolls back
	// with zero data loss.
	createdDirs, err := d.mkdirAllTracked(p.MountPoint)
	if err != nil {
		if rbErr := d.rollbackMount(v, oldPoint); rbErr != nil {
			return nil, fmt.Errorf("创建挂载目录失败（%v），且回滚挂回 %s 失败：%w", err, oldPoint, rbErr)
		}
		return nil, fmt.Errorf("创建挂载目录失败（已自动挂回原目录 %s，未执行格式化）: %w", oldPoint, err)
	}

	command := append(append([]string{}, diskReformatMkfs[p.FSType]...), v.Device)
	if _, err := d.run(diskMkfsTimeout, command[0], command[1:]...); err != nil {
		removeCreatedDirs(createdDirs)
		note := d.cleanupStaleFstabOnReformatFailure(v)
		return nil, fmt.Errorf("格式化失败: %w%s", err, note)
	}
	_, _ = d.run(diskQuickTimeout, "udevadm", "settle", "--timeout=10")
	out, err := d.run(diskQuickTimeout, "blkid", "-p", "-s", "UUID", "-o", "value", v.Device)
	newUUID := strings.TrimSpace(out)
	if err != nil || newUUID == "" {
		removeCreatedDirs(createdDirs)
		note := d.cleanupStaleFstabOnReformatFailure(v)
		return nil, fmt.Errorf("格式化完成，但读取 UUID 失败: %v%s", err, note)
	}
	_, mountErr := d.run(2*time.Minute, "mount", "-t", p.FSType, v.Device, p.MountPoint)
	if mountErr == nil {
		if _, points, err := d.mountPoints(); err != nil {
			mountErr = err
		} else if _, ok := points[p.MountPoint]; !ok {
			mountErr = errors.New("挂载命令已执行，但系统中没有看到该挂载点，请在机器上检查")
		}
	}
	if mountErr != nil {
		removeCreatedDirs(createdDirs)
		note := d.cleanupStaleFstabOnReformatFailure(v)
		return nil, fmt.Errorf("挂载失败: %w%s", mountErr, note)
	}

	result := &proto.DiskMountResult{
		Device:        v.Device,
		MountPoint:    p.MountPoint,
		PreviousPoint: oldPoint,
		FSType:        p.FSType,
		UUID:          newUUID,
		Formatted:     true,
		Persistent:    v.Persistent,
	}
	if _, warning, err := d.syncFstab(v, newUUID, p.FSType, p.MountPoint, p.Persistent); err != nil {
		if p.Persistent {
			result.Persistent = false
			result.Warning = "已格式化并挂载，但更新开机自动挂载失败：" + err.Error()
		} else {
			result.Warning = "已格式化并挂载，但清理旧开机自动挂载失败：" + err.Error()
		}
	} else {
		result.Persistent = p.Persistent
		result.Warning = warning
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
		if specMatchesUUID(entry.spec, uuid) || entry.point == point {
			return "", fmt.Errorf("%s 中已有该设备或目录的配置", d.fstab)
		}
	}
	data, err := os.ReadFile(d.fstab)
	existsBefore := true
	if os.IsNotExist(err) {
		existsBefore = false
		data = nil
		err = nil
	}
	if err != nil {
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
	newContent := append(append([]byte(nil), data...), []byte(line)...)
	err = atomicWriteFile(d.fstab, newContent, 0o644)
	if err == nil {
		// The system itself must read the line back as intended.
		var out string
		out, err = d.run(diskQuickTimeout, "findmnt", "--fstab", "-n", "-o", "TARGET", "--source", "UUID="+uuid)
		if err == nil && strings.TrimSpace(out) != point {
			err = fmt.Errorf("系统读到的挂载目录是 %q", strings.TrimSpace(out))
		}
	}
	if err != nil {
		if !existsBefore {
			removeRealFile(d.fstab)
		} else {
			_ = atomicWriteFile(d.fstab, data, 0o644)
		}
		return "", fmt.Errorf("写入 %s 失败，已恢复原内容: %w", d.fstab, err)
	}
	if _, err := d.run(diskQuickTimeout, "systemctl", "daemon-reload"); err != nil {
		warning = "已写入开机自动挂载；通知 systemd 重新读取失败，重启后生效"
	}
	return warning, nil
}

func resolveRealFilePath(targetPath string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(targetPath); err == nil {
		return resolved, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return targetPath, nil
}

func removeRealFile(targetPath string) {
	if realPath, err := resolveRealFilePath(targetPath); err == nil {
		_ = os.Remove(realPath)
	} else {
		_ = os.Remove(targetPath)
	}
}

// atomicWriteFile replaces targetPath via a synced temporary file in the same
// directory, never truncating the live file in place.
func atomicWriteFile(targetPath string, content []byte, defaultPerm os.FileMode) error {
	realPath, err := resolveRealFilePath(targetPath)
	if err != nil {
		return err
	}
	perm := defaultPerm
	if info, err := os.Stat(realPath); err == nil {
		perm = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(realPath)
	f, err := os.CreateTemp(dir, "."+filepath.Base(realPath)+".jarpilot-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func(e error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return e
	}
	if _, err := f.Write(content); err != nil {
		return cleanup(err)
	}
	if err := f.Chmod(perm); err != nil {
		return cleanup(err)
	}
	if err := f.Sync(); err != nil {
		return cleanup(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, realPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if df, err := os.Open(dir); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return nil
}

// syncFstab adds, updates in-place, or removes the fstab entry belonging to v,
// backing up fstab first and restoring the exact original bytes if findmnt fails.
func (d *diskTool) syncFstab(v *proto.DiskVolume, newUUID, fstype, newPoint string, wantPersistent bool) (changed bool, warning string, err error) {
	data, err := os.ReadFile(d.fstab)
	existsBefore := true
	if os.IsNotExist(err) {
		existsBefore = false
		data = nil
		err = nil
	}
	if err != nil {
		return false, "", err
	}
	raw := string(data)
	var rawLines []string
	if raw != "" {
		rawLines = strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	}
	matchesLine := func(line string) bool {
		entry, ok := parseFstabLine(line)
		if !ok {
			return false
		}
		if d.entryMatchesVolume(entry, v) {
			return true
		}
		if newUUID != "" && specMatchesUUID(entry.spec, newUUID) {
			return true
		}
		return false
	}

	if !wantPersistent {
		var kept []string
		matched := 0
		for _, line := range rawLines {
			if matchesLine(line) {
				matched++
				continue
			}
			kept = append(kept, line)
		}
		if matched == 0 {
			return false, "", nil
		}
		backup := fmt.Sprintf("%s.jarpilot-%s.bak", d.fstab, time.Now().Format("20060102-150405"))
		if err := os.WriteFile(backup, data, 0o644); err != nil {
			return false, "", fmt.Errorf("备份 %s 失败: %w", d.fstab, err)
		}
		var newContent string
		if len(kept) > 0 {
			newContent = strings.Join(kept, "\n") + "\n"
		}
		if err := atomicWriteFile(d.fstab, []byte(newContent), 0o644); err != nil {
			_ = atomicWriteFile(d.fstab, data, 0o644)
			return false, "", fmt.Errorf("更新 %s 失败: %w", d.fstab, err)
		}
		if _, err := d.run(diskQuickTimeout, "systemctl", "daemon-reload"); err != nil {
			warning = "已从开机自动挂载移除；通知 systemd 重新读取失败，重启后生效"
		}
		return true, warning, nil
	}

	pass := "0"
	if strings.HasPrefix(fstype, "ext") {
		pass = "2"
	}
	desired := fmt.Sprintf("UUID=%s %s %s defaults,nofail 0 %s", newUUID, newPoint, fstype, pass)
	var outLines []string
	matched := 0
	exactSame := false
	for _, line := range rawLines {
		if matchesLine(line) {
			matched++
			if matched == 1 {
				if strings.TrimRight(line, "\r") == desired {
					exactSame = true
				}
				outLines = append(outLines, desired)
			}
			continue
		}
		outLines = append(outLines, line)
	}
	if matched == 1 && exactSame {
		return false, "", nil
	}
	if matched == 0 {
		outLines = append(outLines, desired)
	}
	backup := fmt.Sprintf("%s.jarpilot-%s.bak", d.fstab, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(backup, data, 0o644); err != nil {
		return false, "", fmt.Errorf("备份 %s 失败: %w", d.fstab, err)
	}
	newContent := strings.Join(outLines, "\n") + "\n"
	err = atomicWriteFile(d.fstab, []byte(newContent), 0o644)
	if err == nil {
		var out string
		out, err = d.run(diskQuickTimeout, "findmnt", "--fstab", "-n", "-o", "TARGET", "--source", "UUID="+newUUID)
		if err == nil && strings.TrimSpace(out) != newPoint {
			err = fmt.Errorf("系统读到的挂载目录是 %q", strings.TrimSpace(out))
		}
	}
	if err != nil {
		if !existsBefore {
			removeRealFile(d.fstab)
		} else {
			_ = atomicWriteFile(d.fstab, data, 0o644)
		}
		return false, "", fmt.Errorf("写入 %s 失败，已恢复原内容: %w", d.fstab, err)
	}
	if _, err := d.run(diskQuickTimeout, "systemctl", "daemon-reload"); err != nil {
		warning = "已写入开机自动挂载；通知 systemd 重新读取失败，重启后生效"
	}
	return true, warning, nil
}

func (c *Connector) diskTool() (*diskTool, string) {
	diskOnce.Do(func() {
		diskHost, diskUnsupported = newDiskTool()
		if diskHost != nil {
			if exe, err := os.Executable(); err == nil {
				diskHost.addProtected(exe)
			}
		}
	})
	if diskHost != nil && c != nil && c.paths.Base != "" {
		diskHost.addProtected(c.paths.Base)
	}
	return diskHost, diskUnsupported
}

var (
	diskOnce        sync.Once
	diskHost        *diskTool
	diskUnsupported string
)
