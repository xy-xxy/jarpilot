package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// fakeHost stands in for a Linux machine: lsblk output, mounts, fstab and the
// commands that change them.
type fakeHost struct {
	t         *testing.T
	tool      *diskTool
	lsblk     string
	blkidUUID string
	signed    map[string]string // device -> wipefs output
	busy      map[string]bool
	failing   map[string]error
	onUmount  func(point string)
	commands  []string
}

const lsblkRows = `KNAME="sr0" PKNAME="" TYPE="rom" MAJ:MIN="11:0" SIZE="1073741312" RO="0" FSTYPE="" LABEL="" UUID="" MOUNTPOINT="" MODEL="QEMU DVD-ROM"
KNAME="vda" PKNAME="" TYPE="disk" MAJ:MIN="253:0" SIZE="42949672960" RO="0" FSTYPE="" LABEL="" UUID="" MOUNTPOINT="" MODEL=""
KNAME="vda1" PKNAME="vda" TYPE="part" MAJ:MIN="253:1" SIZE="1048576" RO="0" FSTYPE="" LABEL="" UUID="" MOUNTPOINT="" MODEL=""
KNAME="vda2" PKNAME="vda" TYPE="part" MAJ:MIN="253:2" SIZE="42947575808" RO="0" FSTYPE="xfs" LABEL="" UUID="root-uuid" MOUNTPOINT="/" MODEL=""
KNAME="vdb" PKNAME="" TYPE="disk" MAJ:MIN="253:16" SIZE="536870912000" RO="0" FSTYPE="" LABEL="" UUID="" MOUNTPOINT="" MODEL="Data\x20Disk "
KNAME="vdc" PKNAME="" TYPE="disk" MAJ:MIN="253:32" SIZE="107374182400" RO="0" FSTYPE="ext4" LABEL="old" UUID="vdc-uuid" MOUNTPOINT="" MODEL=""
KNAME="vdd" PKNAME="" TYPE="disk" MAJ:MIN="253:48" SIZE="107374182400" RO="0" FSTYPE="LVM2_member" LABEL="" UUID="pv" MOUNTPOINT="" MODEL=""
KNAME="dm-0" PKNAME="vdd" TYPE="lvm" MAJ:MIN="252:0" SIZE="107370000384" RO="0" FSTYPE="xfs" LABEL="" UUID="lv-uuid" MOUNTPOINT="" MODEL=""
KNAME="vde" PKNAME="" TYPE="disk" MAJ:MIN="253:64" SIZE="107374182400" RO="0" FSTYPE="swap" LABEL="" UUID="sw" MOUNTPOINT="[SWAP]" MODEL=""
KNAME="vdf" PKNAME="" TYPE="disk" MAJ:MIN="253:80" SIZE="107374182400" RO="0" FSTYPE="" LABEL="" UUID="" MOUNTPOINT="" MODEL=""
KNAME="vdg" PKNAME="" TYPE="disk" MAJ:MIN="253:96" SIZE="107374182400" RO="1" FSTYPE="" LABEL="" UUID="" MOUNTPOINT="" MODEL=""
KNAME="vdh" PKNAME="" TYPE="disk" MAJ:MIN="253:112" SIZE="107374182400" RO="0" FSTYPE="ntfs" LABEL="" UUID="nt" MOUNTPOINT="" MODEL=""
KNAME="vdi" PKNAME="" TYPE="disk" MAJ:MIN="253:128" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdi-uuid" MOUNTPOINT="/srv/pics" MODEL=""
KNAME="vdj" PKNAME="" TYPE="disk" MAJ:MIN="253:144" SIZE="107374182400" RO="0" FSTYPE="ext4" LABEL="" UUID="vdj-uuid" MOUNTPOINT="" MODEL=""
`

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()
	root := t.TempDir()
	h := &fakeHost{t: t, lsblk: lsblkRows, blkidUUID: "new-uuid", signed: map[string]string{"/dev/vdf": "DEVICE OFFSET TYPE\nvdf 0x1fe gpt\n"}, busy: map[string]bool{}, failing: map[string]error{}}
	h.tool = &diskTool{
		run: h.run, root: root, fstab: filepath.Join(root, "fstab"), mountinfo: filepath.Join(root, "mountinfo"),
		lookPath: func(name string) (string, error) {
			if strings.HasPrefix(name, "mkfs.") {
				return "/sbin/" + name, nil
			}
			return "", errors.New("not found")
		},
		exclusive: func(device string) error {
			if h.busy[device] {
				return errors.New("device or resource busy")
			}
			return nil
		},
		usage: func(string) (uint64, uint64, bool) { return 10, 90, true },
	}
	h.write("fstab", "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=vdj-uuid /archive ext4 defaults,noauto 0 2")
	h.write("mountinfo", "21 1 253:2 / / rw,relatime - xfs /dev/vda2 rw\n40 21 253:128 / /srv/pics rw - xfs /dev/vdi rw\n41 21 0:4 / /proc rw - proc proc rw\n")
	for _, dir := range []string{"srv/pics", "opt/app", "var/empty", "mnt", "archive"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.write("opt/app/file", "x")
	return h
}

func (h *fakeHost) write(name, data string) {
	h.t.Helper()
	path := filepath.Join(h.tool.root, name)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *fakeHost) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(h.tool.root, name))
	return string(data)
}

func (h *fakeHost) run(_ time.Duration, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	err := h.failing[line]
	if err == nil {
		err = h.failing[name]
	}
	if err != nil {
		h.commands = append(h.commands, line+" !")
		return "", err
	}
	device := args[len(args)-1]
	switch name {
	case "lsblk":
		return h.lsblk, nil
	case "wipefs":
		return h.signed[device], nil
	case "blkid":
		return h.blkidUUID + "\n", nil
	case "findmnt":
		for _, entry := range mustEntries(h) {
			if entry.spec == device {
				return entry.point + "\n", nil
			}
		}
		return "", errors.New("not found")
	case "umount":
		h.commands = append(h.commands, line)
		var kept []string
		for _, ml := range strings.Split(h.read("mountinfo"), "\n") {
			left, _, ok := strings.Cut(ml, " - ")
			f := strings.Fields(left)
			if ok && len(f) >= 5 && unescapeOctal(f[4]) == device {
				continue
			}
			if ml != "" {
				kept = append(kept, ml)
			}
		}
		content := ""
		if len(kept) > 0 {
			content = strings.Join(kept, "\n") + "\n"
		}
		if err := os.WriteFile(h.tool.mountinfo, []byte(content), 0o644); err != nil {
			return "", err
		}
		h.lsblk = strings.ReplaceAll(h.lsblk, fmt.Sprintf(`MOUNTPOINT="%s"`, device), `MOUNTPOINT=""`)
		if h.onUmount != nil {
			h.onUmount(device)
		}
		return "", nil
	case "mount":
		h.commands = append(h.commands, line)
		if len(args) >= 3 && args[0] == "-o" && strings.HasPrefix(args[1], "remount") {
			if hasMountOpt(args[1], "rw") {
				var updated []string
				for _, ml := range strings.Split(h.read("mountinfo"), "\n") {
					left, right, ok := strings.Cut(ml, " - ")
					f, g := strings.Fields(left), strings.Fields(right)
					if ok && len(f) >= 6 && len(g) >= 3 && unescapeOctal(f[4]) == device {
						f[5] = strings.ReplaceAll(f[5], "ro", "rw")
						g[2] = strings.ReplaceAll(g[2], "ro", "rw")
						ml = strings.Join(f, " ") + " - " + strings.Join(g, " ")
					}
					if ml != "" {
						updated = append(updated, ml)
					}
				}
				if err := os.WriteFile(h.tool.mountinfo, []byte(strings.Join(updated, "\n")+"\n"), 0o644); err != nil {
					return "", err
				}
			}
			return "", nil
		}
		fstype := args[1]
		source := args[len(args)-2]
		mode := "rw"
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-o" && hasMountOpt(args[i+1], "ro") {
				mode = "ro"
			}
		}
		if err := os.WriteFile(h.tool.mountinfo, []byte(h.read("mountinfo")+fmt.Sprintf("50 21 9:9 / %s %s - %s %s %s\n", device, mode, fstype, source, mode)), 0o644); err != nil {
			return "", err
		}
		return "", nil
	}
	h.commands = append(h.commands, line)
	return "", nil
}

func mustEntries(h *fakeHost) []fstabEntry {
	entries, err := h.tool.fstabEntries()
	if err != nil {
		h.t.Fatal(err)
	}
	return entries
}

func (h *fakeHost) volumes() map[string]proto.DiskVolume {
	h.t.Helper()
	list, err := h.tool.List()
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]proto.DiskVolume{}
	for _, v := range list.Volumes {
		out[v.Name] = v
	}
	return out
}

func (h *fakeHost) request(name, point string) proto.DiskMountPayload {
	v := h.volumes()[name]
	p := proto.DiskMountPayload{Device: v.Device, Size: v.Size, UUID: v.UUID, Action: v.Action, MountPoint: point, Persistent: true}
	if v.Action == "format" {
		p.FSType, p.Confirm = "xfs", name
	}
	return p
}

func skipOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux paths")
	}
}

func TestDiskListOffersOnlySafeActions(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	volumes := h.volumes()
	if _, ok := volumes["sr0"]; ok {
		t.Fatal("optical drive is listed")
	}
	for name, want := range map[string]struct{ action, blocked string }{
		"vda": {"", ""}, "vda1": {"", "容量过小"}, "vda2": {"", ""}, "vdb": {"format", ""}, "vdc": {"mount", ""},
		"vdd": {"", ""}, "dm-0": {"mount", ""}, "vde": {"", "交换分区"}, "vdf": {"", "分区表或数据签名"}, "vdg": {"", "只读"},
		"vdh": {"", "ntfs"}, "vdi": {"persist", ""}, "vdj": {"mount", ""},
	} {
		v := volumes[name]
		if v.Action != want.action || want.blocked == "" && v.Blocked != "" || !strings.Contains(v.Blocked, want.blocked) {
			t.Errorf("%s = %+v, want %+v", name, v, want)
		}
	}
	if v := volumes["vda2"]; v.MountPoint != "/" || !v.Persistent || v.Used != 10 {
		t.Errorf("root volume = %+v", v)
	}
	if v := volumes["vdb"]; v.Model != "Data Disk" || v.Size != 536870912000 || v.Device != "/dev/vdb" {
		t.Errorf("vdb = %+v", v)
	}
	if v := volumes["vdj"]; !v.Persistent || v.ConfiguredPoint != "/archive" {
		t.Errorf("vdj = %+v", v)
	}
	// Older lsblk names the column MAJ:MIN, newer MAJ_MIN.
	h.lsblk = strings.ReplaceAll(lsblkRows, "MAJ:MIN", "MAJ_MIN")
	if v := h.volumes()["vdi"]; v.MountPoint != "/srv/pics" {
		t.Errorf("new lsblk: %+v", v)
	}
	// Without a partitioner's word that the disk is blank nothing is offered.
	h.failing["wipefs"] = errors.New("permission denied")
	if v := h.volumes()["vdb"]; v.Action != "" || !strings.Contains(v.Blocked, "无法确认") {
		t.Errorf("unverified blank disk = %+v", v)
	}
}

func TestDiskFormatMountsAndPersists(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	before := h.read("fstab")
	result, err := h.tool.Mount(h.request("vdb", "/data/store"))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Formatted || !result.Persistent || result.UUID != "new-uuid" || result.MountPoint != "/data/store" || result.Warning != "" {
		t.Fatalf("result = %+v", result)
	}
	if got := strings.Join(h.commands, "\n"); got != "mkfs.xfs -q /dev/vdb\nudevadm settle --timeout=10\nmount -t xfs /dev/vdb /data/store\nsystemctl daemon-reload" {
		t.Fatalf("commands:\n%s", got)
	}
	if got := h.read("fstab"); got != before+"\nUUID=new-uuid /data/store xfs defaults,nofail 0 0\n" {
		t.Fatalf("fstab:\n%s", got)
	}
	backups, _ := filepath.Glob(filepath.Join(h.tool.root, "fstab.jarpilot-*.bak"))
	if len(backups) != 1 || h.read(filepath.Base(backups[0])) != before {
		t.Fatalf("fstab backup = %v", backups)
	}
	if info, err := os.Stat(filepath.Join(h.tool.root, "data", "store")); err != nil || !info.IsDir() {
		t.Fatalf("mount point: %v", err)
	}
}

func TestDiskMountsExistingFilesystemWithoutFormatting(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	p := h.request("vdc", "/var/empty")
	p.Persistent, p.FSType, p.Confirm = false, "xfs", "vdc"
	result, err := h.tool.Mount(p)
	if err != nil || result.Formatted || result.Persistent || result.FSType != "ext4" {
		t.Fatalf("%+v %v", result, err)
	}
	if got := strings.Join(h.commands, "\n"); got != "mount -t ext4 /dev/vdc /var/empty" {
		t.Fatalf("commands:\n%s", got)
	}
	// An ext filesystem is checked at boot after the root filesystem.
	h = newFakeHost(t)
	if _, err := h.tool.Mount(h.request("vdc", "/var/empty")); err != nil || !strings.HasSuffix(h.read("fstab"), "UUID=vdc-uuid /var/empty ext4 defaults,nofail 0 2\n") {
		t.Fatalf("%v\n%s", err, h.read("fstab"))
	}
	// A disk with an fstab entry can only go where that entry says.
	h = newFakeHost(t)
	if _, err := h.tool.Mount(h.request("vdj", "/var/empty")); err == nil || !strings.Contains(err.Error(), "/archive") {
		t.Fatalf("configured disk: %v", err)
	}
	before := h.read("fstab")
	if result, err := h.tool.Mount(h.request("vdj", "/archive")); err != nil || !result.Persistent || h.read("fstab") != before {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestDiskPersistsMountedVolume(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	result, err := h.tool.Mount(h.request("vdi", "/ignored"))
	if err != nil || !result.Persistent || result.MountPoint != "/srv/pics" {
		t.Fatalf("%+v %v", result, err)
	}
	if !strings.HasSuffix(h.read("fstab"), "UUID=vdi-uuid /srv/pics xfs defaults,nofail 0 0\n") || strings.Join(h.commands, "") != "systemctl daemon-reload" {
		t.Fatalf("fstab:\n%s\n%v", h.read("fstab"), h.commands)
	}
	if v := h.volumes()["vdi"]; v.Action != "" || !v.Persistent {
		t.Fatalf("vdi = %+v", v)
	}
}

func TestDiskRefusesUnsafeRequests(t *testing.T) {
	skipOnWindows(t)
	for name, tc := range map[string]struct {
		disk    string
		point   string
		prepare func(h *fakeHost, p *proto.DiskMountPayload)
		want    string
	}{
		"no confirmation":   {"vdb", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Confirm = "" }, "确认格式化"},
		"wrong name":        {"vdb", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Confirm = "vdc" }, "确认格式化"},
		"size changed":      {"vdb", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Size++ }, "已变化"},
		"uuid changed":      {"vdc", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.UUID = "other" }, "已变化"},
		"format with data":  {"vdc", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Action, p.FSType, p.Confirm = "format", "xfs", "vdc" }, "已变化"},
		"partition table":   {"vdf", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Action, p.FSType, p.Confirm = "format", "xfs", "vdf" }, "签名"},
		"root disk":         {"vda2", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Action, p.FSType, p.Confirm = "format", "xfs", "vda2" }, "已变化"},
		"parent of parts":   {"vda", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Action, p.FSType, p.Confirm = "format", "xfs", "vda" }, "已变化"},
		"unknown device":    {"vdb", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.Device = "/dev/vdb; reboot" }, "没有找到"},
		"unknown fs":        {"vdb", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { p.FSType = "ntfs" }, "文件系统"},
		"in use":            {"vdb", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { h.busy["/dev/vdb"] = true }, "正在被系统使用"},
		"signature appears": {"vdb", "/data", func(h *fakeHost, p *proto.DiskMountPayload) { h.signed["/dev/vdb"] = "vdb 0x0 xfs" }, "签名"},
		"relative point":    {"vdb", "data", nil, "绝对路径"},
		"unclean point":     {"vdb", "/data/../etc", nil, "绝对路径"},
		"root point":        {"vdb", "/", nil, "绝对路径"},
		"space":             {"vdb", "/my data", nil, "空格"},
		"fstab injection":   {"vdb", "/data\n/dev/sda1", nil, "空格"},
		"system point":      {"vdb", "/etc/data", nil, "系统目录"},
		"usr":               {"vdb", "/usr/share/x", nil, "系统目录"},
		"not empty":         {"vdb", "/opt/app", nil, "不是空的"},
		"file":              {"vdb", "/opt/app/file", nil, "不是目录"},
		"mounted point":     {"vdb", "/srv/pics", nil, "已经是挂载点"},
		"fstab point":       {"vdb", "/archive", nil, "已为目录"},
		"symlink": {"vdb", "/link/sub", func(h *fakeHost, p *proto.DiskMountPayload) {
			if err := os.Symlink("/etc", filepath.Join(h.tool.root, "link")); err != nil {
				h.t.Fatal(err)
			}
		}, "符号链接"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newFakeHost(t)
			p := h.request(tc.disk, tc.point)
			if tc.prepare != nil {
				tc.prepare(h, &p)
			}
			before := h.read("fstab")
			if _, err := h.tool.Mount(p); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if len(h.commands) != 0 || h.read("fstab") != before {
				t.Fatalf("refused request ran %v", h.commands)
			}
		})
	}
}

func TestDiskFailuresLeaveNothingHalfDone(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	before := h.read("fstab")
	h.failing["mount"] = errors.New("mount: wrong fs type")
	if _, err := h.tool.Mount(h.request("vdc", "/data/new")); err == nil || !strings.Contains(err.Error(), "wrong fs type") {
		t.Fatalf("error = %v", err)
	}
	if exists(filepath.Join(h.tool.root, "data", "new")) || h.read("fstab") != before {
		t.Fatal("failed mount left a directory or an fstab entry")
	}
	// A line the system does not read back is taken out again.
	h = newFakeHost(t)
	h.failing["findmnt"] = errors.New("parse error")
	result, err := h.tool.Mount(h.request("vdc", "/data"))
	if err != nil || result.Persistent || !strings.Contains(result.Warning, "没有写入") || h.read("fstab") != before {
		t.Fatalf("%+v %v\n%s", result, err, h.read("fstab"))
	}
	// systemd is told, but not required.
	h = newFakeHost(t)
	h.failing["systemctl"] = errors.New("not found")
	if result, err := h.tool.Mount(h.request("vdc", "/data")); err != nil || !result.Persistent || !strings.Contains(result.Warning, "systemd") {
		t.Fatalf("%+v %v", result, err)
	}
	h = newFakeHost(t)
	h.failing["mkfs.xfs"] = errors.New("I/O error")
	if _, err := h.tool.Mount(h.request("vdb", "/data")); err == nil || !strings.Contains(err.Error(), "格式化失败") || exists(filepath.Join(h.tool.root, "data")) {
		t.Fatalf("error = %v", err)
	}
}

func TestDiskDirsShowsWhereAVolumeCanGo(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	for _, dir := range []string{"etc", "data", "lost+found"} {
		if err := os.Mkdir(filepath.Join(h.tool.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	result, err := h.tool.Dirs("")
	if err != nil || result.Path != "/" || result.Usable {
		t.Fatalf("%+v %v", result, err)
	}
	dirs := map[string]proto.DiskDir{}
	for _, dir := range result.Dirs {
		dirs[dir.Path] = dir
	}
	if _, ok := dirs["/lost+found"]; ok || !dirs["/data"].Usable || dirs["/etc"].Usable || dirs["/opt"].Usable || !strings.Contains(dirs["/opt"].Reason, "不是空的") || dirs["/etc"].Reason == "" {
		t.Fatalf("dirs = %+v", dirs)
	}
	if sub, err := h.tool.Dirs("/srv"); err != nil || len(sub.Dirs) != 1 || !sub.Dirs[0].Mounted || sub.Dirs[0].Usable {
		t.Fatalf("%+v %v", sub, err)
	}
	for _, bad := range []string{"srv", "/srv/../etc", "/missing"} {
		if _, err := h.tool.Dirs(bad); err == nil {
			t.Errorf("%q was listed", bad)
		}
	}
	list, err := h.tool.List()
	if err != nil || len(list.Suggested) == 0 || list.Suggested[0] != "/data" || strings.Join(list.Filesystems, ",") != "xfs,ext4" {
		t.Fatalf("%+v %v", list, err)
	}
	h.write("data/file", "x")
	if list, _ := h.tool.List(); list.Suggested[0] == "/data" {
		t.Fatalf("suggested a directory in use: %v", list.Suggested)
	}
}

func TestDiskMountedActionsClassification(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	h.lsblk += `KNAME="vdk" PKNAME="" TYPE="disk" MAJ:MIN="253:160" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdk-uuid" MOUNTPOINT="/data1" MODEL=""
KNAME="vdl" PKNAME="" TYPE="disk" MAJ:MIN="253:176" SIZE="107374182400" RO="1" FSTYPE="ext4" LABEL="" UUID="vdl-uuid" MOUNTPOINT="/mnt/rodev" MODEL=""
KNAME="vdm" PKNAME="" TYPE="disk" MAJ:MIN="253:192" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdm-uuid" MOUNTPOINT="/boot" MODEL=""
KNAME="vdn" PKNAME="" TYPE="disk" MAJ:MIN="253:208" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdn-uuid" MOUNTPOINT="/var" MODEL=""
KNAME="vdo" PKNAME="" TYPE="disk" MAJ:MIN="253:224" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdo-uuid" MOUNTPOINT="/var/data" MODEL=""
KNAME="vdp" PKNAME="" TYPE="disk" MAJ:MIN="253:240" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdp-uuid" MOUNTPOINT="/multi1" MODEL=""
KNAME="vdq" PKNAME="" TYPE="disk" MAJ:MIN="253:241" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdq-uuid" MOUNTPOINT="/parent" MODEL=""
KNAME="vdr" PKNAME="" TYPE="disk" MAJ:MIN="253:242" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdr-uuid" MOUNTPOINT="/parent/sub" MODEL=""
KNAME="vds" PKNAME="" TYPE="disk" MAJ:MIN="253:243" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vds-uuid" MOUNTPOINT="/opt/agentdisk" MODEL=""
`
	h.write("fstab", h.read("fstab")+"\nUUID=vdk-uuid /data1 xfs defaults,nofail 0 0\n")
	h.write("mountinfo", h.read("mountinfo")+
		"60 21 253:160 / /data1 ro,relatime - xfs /dev/vdk rw\n"+
		"61 21 253:176 / /mnt/rodev ro - ext4 /dev/vdl ro\n"+
		"62 21 253:192 / /boot rw - xfs /dev/vdm rw\n"+
		"63 21 253:208 / /var rw - xfs /dev/vdn rw\n"+
		"64 21 253:224 / /var/data rw - xfs /dev/vdo rw\n"+
		"65 21 253:240 / /multi1 rw - xfs /dev/vdp rw\n"+
		"66 21 253:240 / /multi2 rw - xfs /dev/vdp rw\n"+
		"67 21 253:241 / /parent rw - xfs /dev/vdq rw\n"+
		"68 67 253:242 / /parent/sub rw - xfs /dev/vdr rw\n"+
		"69 21 253:243 / /opt/agentdisk rw - xfs /dev/vds rw\n")
	h.tool.addProtected(filepath.Join(h.tool.root, "opt/agentdisk/jarpilot-agent"))

	vols := h.volumes()
	// Unpersisted normal data disk: offers legacy "persist" plus full Actions.
	if v := vols["vdi"]; v.Action != "persist" || strings.Join(v.Actions, ",") != "remount,unmount,reformat,persist" || v.MountReadOnly {
		t.Fatalf("vdi = %+v", v)
	}
	// Persisted read-only mounted data disk: Action is empty (legacy safe), MountReadOnly=true, full Actions.
	if v := vols["vdk"]; v.Action != "" || strings.Join(v.Actions, ",") != "remount,unmount,reformat" || !v.MountReadOnly {
		t.Fatalf("vdk = %+v", v)
	}
	// Read-only block device: offers remount & unmount, never reformat.
	if v := vols["vdl"]; !v.MountReadOnly || strings.Join(v.Actions, ",") != "remount,unmount,persist" {
		t.Fatalf("vdl = %+v", v)
	}
	// Root and system directories (/boot, /var) have no actions; /var/data is allowed.
	for _, sysName := range []string{"vda2", "vdm", "vdn"} {
		if v := vols[sysName]; v.Action != "" || len(v.Actions) != 0 {
			t.Fatalf("system volume %s offered actions: %+v", sysName, v)
		}
	}
	if v := vols["vdo"]; strings.Join(v.Actions, ",") != "remount,unmount,reformat,persist" {
		t.Fatalf("vdo (/var/data) = %+v", v)
	}
	// Multi-mounted device is blocked, as are bind-subroot mounts (f[3] != "/") and same-directory over-mounts.
	if v := vols["vdp"]; v.Action != "" || len(v.Actions) != 0 || !strings.Contains(v.Blocked, "多层挂载") {
		t.Fatalf("vdp (multi-mount) = %+v", v)
	}
	hBind := newFakeHost(t)
	hBind.write("mountinfo", "21 1 253:2 / / rw - xfs /dev/vda2 rw\n40 21 253:128 /sub /srv/pics rw - xfs /dev/vdi rw\n")
	if v := hBind.volumes()["vdi"]; v.Action != "" || len(v.Actions) != 0 || !strings.Contains(v.Blocked, "多层挂载") {
		t.Fatalf("bind subroot = %+v", v)
	}
	hOver := newFakeHost(t)
	hOver.lsblk += `KNAME="vdk" PKNAME="" TYPE="disk" MAJ:MIN="253:160" SIZE="107374182400" RO="0" FSTYPE="xfs" LABEL="" UUID="vdk-uuid" MOUNTPOINT="/srv/pics" MODEL=""` + "\n"
	hOver.write("mountinfo", "21 1 253:2 / / rw - xfs /dev/vda2 rw\n40 21 253:128 / /srv/pics rw - xfs /dev/vdi rw\n41 40 253:160 / /srv/pics rw - xfs /dev/vdk rw\n")
	overVols := hOver.volumes()
	for _, name := range []string{"vdi", "vdk"} {
		v := overVols[name]
		if v.Action != "" || len(v.Actions) != 0 || !strings.Contains(v.Blocked, "多层挂载") {
			t.Fatalf("over-mounted %s = %+v", name, v)
		}
		if _, err := hOver.tool.Mount(proto.DiskMountPayload{
			Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "unmount",
		}); err == nil || !strings.Contains(err.Error(), "多层挂载") {
			t.Fatalf("over-mounted %s unmount err = %v", name, err)
		}
	}
	// Without mkfs tools on the host, reformat is omitted while remount & unmount remain available.
	hNoMkfs := newFakeHost(t)
	hNoMkfs.tool.lookPath = func(string) (string, error) { return "", errors.New("not found") }
	if v := hNoMkfs.volumes()["vdi"]; strings.Join(v.Actions, ",") != "remount,unmount,persist" {
		t.Fatalf("no mkfs actions = %+v", v)
	}
	// Mount point with a child submount only offers in-place remount (+persist), while the child itself has full actions.
	if v := vols["vdq"]; strings.Join(v.Actions, ",") != "remount,persist" {
		t.Fatalf("vdq (has submount) = %+v", v)
	}
	if v := vols["vdr"]; strings.Join(v.Actions, ",") != "remount,unmount,reformat,persist" {
		t.Fatalf("vdr (child mount) = %+v", v)
	}
	// Mount point hosting JarPilot Agent itself only offers in-place remount (+persist), rejecting unmount/move/reformat.
	if v := vols["vds"]; strings.Join(v.Actions, ",") != "remount,persist" {
		t.Fatalf("vds (hosts agent) = %+v", v)
	}
	for _, action := range []string{"unmount", "reformat", "remount"} {
		v := vols["vds"]
		p := proto.DiskMountPayload{Device: v.Device, Size: v.Size, UUID: v.UUID, Action: action, MountPoint: "/data/moved", FSType: "xfs", Confirm: v.Name}
		if _, err := h.tool.Mount(p); err == nil || !strings.Contains(err.Error(), "JarPilot Agent 运行在 /opt/agentdisk 下") {
			t.Fatalf("agent disk %s err = %v", action, err)
		}
		vq := vols["vdq"]
		pq := proto.DiskMountPayload{Device: vq.Device, Size: vq.Size, UUID: vq.UUID, Action: action, MountPoint: "/data/moved", FSType: "xfs", Confirm: vq.Name}
		if _, err := h.tool.Mount(pq); err == nil || !strings.Contains(err.Error(), "包含子挂载点 /parent/sub") {
			t.Fatalf("submount disk %s err = %v", action, err)
		}
	}
}

func TestDiskRemountInPlaceRestoresRWAndSyncsFstab(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	// Make /srv/pics read-only in superblock options.
	h.write("mountinfo", "21 1 253:2 / / rw,relatime - xfs /dev/vda2 rw\n40 21 253:128 / /srv/pics ro - xfs /dev/vdi ro\n")
	v := h.volumes()["vdi"]
	if !v.MountReadOnly {
		t.Fatalf("expected MountReadOnly on vdi: %+v", v)
	}
	res, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/srv/pics", Persistent: true,
	})
	if err != nil || !res.Persistent || res.MountPoint != "/srv/pics" || res.PreviousPoint != "/srv/pics" {
		t.Fatalf("remount in-place: %+v %v", res, err)
	}
	if got := strings.Join(h.commands, "\n"); got != "mount -o remount,rw /srv/pics\nsystemctl daemon-reload" {
		t.Fatalf("commands:\n%s", got)
	}
	if v2 := h.volumes()["vdi"]; v2.MountReadOnly || !v2.Persistent || v2.Action != "" {
		t.Fatalf("after remount rw: %+v", v2)
	}
	if !strings.Contains(h.read("fstab"), "UUID=vdi-uuid /srv/pics xfs defaults,nofail 0 0\n") {
		t.Fatalf("fstab missing vdi:\n%s", h.read("fstab"))
	}

	// Remounting in-place with Persistent=false removes the fstab line while preserving comments and other entries.
	h.commands = nil
	v = h.volumes()["vdi"]
	res, err = h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/srv/pics", Persistent: false,
	})
	if err != nil || res.Persistent {
		t.Fatalf("remount drop fstab: %+v %v", res, err)
	}
	if strings.Contains(h.read("fstab"), "vdi-uuid") || !strings.Contains(h.read("fstab"), "# comment") || !strings.Contains(h.read("fstab"), "UUID=root-uuid") {
		t.Fatalf("fstab corrupted:\n%s", h.read("fstab"))
	}

	// If findmnt fails when syncing fstab, original fstab bytes are restored in full.
	before := h.read("fstab")
	h.failing["findmnt"] = errors.New("parse error")
	res, err = h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/srv/pics", Persistent: true,
	})
	if err != nil || res.Persistent || !strings.Contains(res.Warning, "没有写入开机自动挂载") || h.read("fstab") != before {
		t.Fatalf("findmnt rollback: %+v %v\n%s", res, err, h.read("fstab"))
	}
	delete(h.failing, "findmnt")

	// Read-only block device uses "mount -o remount" without forcing ",rw".
	hRO := newFakeHost(t)
	hRO.lsblk = strings.ReplaceAll(lsblkRows, `KNAME="vdi" PKNAME="" TYPE="disk" MAJ:MIN="253:128" SIZE="107374182400" RO="0"`, `KNAME="vdi" PKNAME="" TYPE="disk" MAJ:MIN="253:128" SIZE="107374182400" RO="1"`)
	vro := hRO.volumes()["vdi"]
	if _, err := hRO.tool.Mount(proto.DiskMountPayload{
		Device: vro.Device, Size: vro.Size, UUID: vro.UUID, Action: "remount", MountPoint: "/srv/pics", Persistent: false,
	}); err != nil || strings.Join(hRO.commands, "\n") != "mount -o remount /srv/pics" {
		t.Fatalf("ro block remount: %v %v", err, hRO.commands)
	}
}

func TestDiskRemountChangesMountDirectoryAndRollsBackOnFailure(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	h.write("fstab", "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=vdi-uuid /srv/pics xfs defaults,nofail 0 0\nUUID=vdj-uuid /archive ext4 defaults,noauto 0 2\n")
	v := h.volumes()["vdi"]

	// Cannot move inside current mount point.
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/srv/pics/sub", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "不能位于当前挂载目录 /srv/pics 内部") {
		t.Fatalf("nested point err = %v", err)
	}
	// Cannot move onto another device's fstab directory.
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/archive", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "配置了其它设备") {
		t.Fatalf("conflicting fstab err = %v", err)
	}
	if len(h.commands) != 0 {
		t.Fatalf("rejected move ran commands: %v", h.commands)
	}

	// umount failure leaves mount and fstab untouched.
	beforeFstab := h.read("fstab")
	h.failing["umount"] = errors.New("target is busy")
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/data/pics", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "target is busy") {
		t.Fatalf("busy umount err = %v", err)
	}
	delete(h.failing, "umount")
	if h.read("fstab") != beforeFstab || h.volumes()["vdi"].MountPoint != "/srv/pics" {
		t.Fatal("failed umount altered state")
	}

	// New mount failure automatically rolls back to /srv/pics and cleans up created directory.
	h.commands = nil
	h.failing["mount -t xfs /dev/vdi /data/pics"] = errors.New("mount point permission denied")
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/data/pics", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "已自动挂回原目录 /srv/pics") {
		t.Fatalf("rollback mount err = %v", err)
	}
	delete(h.failing, "mount -t xfs /dev/vdi /data/pics")
	if exists(filepath.Join(h.tool.root, "data", "pics")) || h.read("fstab") != beforeFstab || h.volumes()["vdi"].MountPoint != "/srv/pics" {
		t.Fatalf("rollback did not restore original state: mount=%s fstab=\n%s", h.volumes()["vdi"].MountPoint, h.read("fstab"))
	}

	// Successful move migrates mount point and updates /etc/fstab in-place.
	h.commands = nil
	res, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/data/pics", Persistent: true,
	})
	if err != nil || res.MountPoint != "/data/pics" || res.PreviousPoint != "/srv/pics" || !res.Persistent {
		t.Fatalf("move directory: %+v %v", res, err)
	}
	if got := strings.Join(h.commands, "\n"); got != "umount /srv/pics\nmount -t xfs /dev/vdi /data/pics\nsystemctl daemon-reload" {
		t.Fatalf("commands:\n%s", got)
	}
	wantFstab := "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=vdi-uuid /data/pics xfs defaults,nofail 0 0\nUUID=vdj-uuid /archive ext4 defaults,noauto 0 2\n"
	if got := h.read("fstab"); got != wantFstab {
		t.Fatalf("fstab:\n%s\nwant:\n%s", got, wantFstab)
	}
}

func TestDiskUnmountVolume(t *testing.T) {
	skipOnWindows(t)
	// Case 1: unmount and keep fstab entry (Persistent: true).
	h := newFakeHost(t)
	fstabWithVdi := "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=vdi-uuid /srv/pics xfs defaults,nofail 0 0\n"
	h.write("fstab", fstabWithVdi)
	v := h.volumes()["vdi"]

	// Busy umount refuses and keeps fstab untouched.
	h.failing["umount"] = errors.New("target is busy")
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "unmount", Persistent: false,
	}); err == nil || !strings.Contains(err.Error(), "target is busy") {
		t.Fatalf("busy umount err = %v", err)
	}
	delete(h.failing, "umount")
	if h.read("fstab") != fstabWithVdi {
		t.Fatal("failed umount deleted fstab entry")
	}

	res, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "unmount", Persistent: true,
	})
	if err != nil || !res.Unmounted || res.PreviousPoint != "/srv/pics" || res.MountPoint != "" || !res.Persistent {
		t.Fatalf("unmount keep fstab: %+v %v", res, err)
	}
	if h.read("fstab") != fstabWithVdi || h.volumes()["vdi"].MountPoint != "" {
		t.Fatalf("fstab changed or still mounted: %+v", h.volumes()["vdi"])
	}

	// Case 2: unmount and remove fstab entry (Persistent: false).
	h = newFakeHost(t)
	h.write("fstab", fstabWithVdi)
	v = h.volumes()["vdi"]
	res, err = h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "unmount", Persistent: false,
	})
	if err != nil || !res.Unmounted || res.Persistent {
		t.Fatalf("unmount remove fstab: %+v %v", res, err)
	}
	if strings.Contains(h.read("fstab"), "vdi-uuid") || h.volumes()["vdi"].MountPoint != "" {
		t.Fatalf("vdi still in fstab or mounted:\n%s", h.read("fstab"))
	}
}

func TestDiskReformatMountedVolumeSafetyAndUUIDSync(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	h.blkidUUID = "reformatted-uuid"
	h.write("fstab", "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=vdi-uuid /srv/pics xfs defaults,nofail 0 0\n")
	v := h.volumes()["vdi"]

	// Missing or wrong confirmation is refused before umount.
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/srv/pics", FSType: "xfs", Confirm: "", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "确认格式化") || len(h.commands) != 0 {
		t.Fatalf("unconfirmed reformat: %v %v", err, h.commands)
	}

	// umount failure aborts immediately and NEVER runs mkfs.
	h.failing["umount"] = errors.New("target is busy")
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/srv/pics", FSType: "xfs", Confirm: "vdi", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "未执行格式化") {
		t.Fatalf("busy umount reformat: %v", err)
	}
	delete(h.failing, "umount")
	for _, cmd := range h.commands {
		if strings.HasPrefix(cmd, "mkfs.") {
			t.Fatalf("mkfs ran after failed umount: %v", h.commands)
		}
	}

	// Exclusive lock failure after umount rolls back original mount without running mkfs.
	h.commands = nil
	h.busy["/dev/vdi"] = true
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/srv/pics", FSType: "xfs", Confirm: "vdi", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "已自动挂回原目录 /srv/pics，未执行格式化") {
		t.Fatalf("exclusive busy reformat: %v", err)
	}
	delete(h.busy, "/dev/vdi")
	if got := strings.Join(h.commands, "\n"); got != "umount /srv/pics\nmount -t xfs /dev/vdi /srv/pics" {
		t.Fatalf("rollback commands:\n%s", got)
	}
	if h.volumes()["vdi"].MountPoint != "/srv/pics" {
		t.Fatal("vdi was not remounted after exclusive check failed")
	}

	// Shadowed file underneath the original mount point discovered after umount rolls back without running mkfs.
	h.commands = nil
	h.onUmount = func(point string) {
		if point == "/srv/pics" {
			h.write("srv/pics/shadowed.txt", "keep")
		}
	}
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/srv/pics", FSType: "xfs", Confirm: "vdi", Persistent: true,
	}); err == nil || !strings.Contains(err.Error(), "已自动挂回原目录 /srv/pics，未执行格式化") {
		t.Fatalf("shadowed dir reformat: %v", err)
	}
	h.onUmount = nil
	_ = os.Remove(filepath.Join(h.tool.root, "srv/pics/shadowed.txt"))

	// Successful XFS reformat uses -f -q, mounts to new directory, and replaces old UUID in fstab with new UUID.
	h.commands = nil
	res, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/data/fresh", FSType: "xfs", Confirm: "vdi", Persistent: true,
	})
	if err != nil || !res.Formatted || !res.Persistent || res.UUID != "reformatted-uuid" || res.MountPoint != "/data/fresh" || res.PreviousPoint != "/srv/pics" {
		t.Fatalf("reformat result: %+v %v", res, err)
	}
	wantCmds := "umount /srv/pics\nmkfs.xfs -f -q /dev/vdi\nudevadm settle --timeout=10\nmount -t xfs /dev/vdi /data/fresh\nsystemctl daemon-reload"
	if got := strings.Join(h.commands, "\n"); got != wantCmds {
		t.Fatalf("commands:\n%s\nwant:\n%s", got, wantCmds)
	}
	wantFstab := "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=reformatted-uuid /data/fresh xfs defaults,nofail 0 0\n"
	if got := h.read("fstab"); got != wantFstab {
		t.Fatalf("fstab:\n%s\nwant:\n%s", got, wantFstab)
	}

	// Reformatting with Persistent=false removes the old UUID entry from fstab so no stale UUID remains.
	h = newFakeHost(t)
	h.blkidUUID = "ext4-new-uuid"
	h.write("fstab", "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=vdi-uuid /srv/pics xfs defaults,nofail 0 0\n")
	v = h.volumes()["vdi"]
	res, err = h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/srv/pics", FSType: "ext4", Confirm: "vdi", Persistent: false,
	})
	if err != nil || !res.Formatted || res.Persistent || res.FSType != "ext4" || res.UUID != "ext4-new-uuid" {
		t.Fatalf("reformat drop fstab: %+v %v", res, err)
	}
	if strings.Contains(h.read("fstab"), "vdi-uuid") || strings.Contains(h.read("fstab"), "ext4-new-uuid") {
		t.Fatalf("stale or unwanted UUID left in fstab:\n%s", h.read("fstab"))
	}
}

func TestDiskFstabDeviceIdentityQuotesTrailingSlashAndUnrelatedEntries(t *testing.T) {
	skipOnWindows(t)
	h := newFakeHost(t)
	// Create /dev/mapper/vg-data -> ../dm-0 and /dev/disk/by-partuuid/part-vdc -> ../../vdc symlinks.
	for _, dir := range []string{"dev/mapper", "dev/disk/by-partuuid", "srv/lv"} {
		if err := os.MkdirAll(filepath.Join(h.tool.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../dm-0", filepath.Join(h.tool.root, "dev/mapper/vg-data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../vdc", filepath.Join(h.tool.root, "dev/disk/by-partuuid/part-vdc")); err != nil {
		t.Fatal(err)
	}
	h.write("mountinfo", h.read("mountinfo")+"70 21 252:0 / /srv/lv rw - xfs /dev/mapper/vg-data rw\n")
	h.write("fstab", strings.Join([]string{
		"# comment",
		"UUID=root-uuid / xfs defaults 0 0",
		"UUID='vdj-uuid' /archive/ ext4 defaults,noauto 0 2",
		"/dev/mapper/vg-data /srv/lv/ xfs defaults 0 0",
		"/dev/disk/by-uuid/vdi-uuid /srv/pics/ xfs defaults 0 0",
		"PARTUUID='part-vdc' /var/empty/ ext4 defaults,noauto 0 2",
	}, "\n")+"\n")

	vols := h.volumes()
	if v := vols["vdj"]; !v.Persistent || v.ConfiguredPoint != "/archive" {
		t.Fatalf("single-quoted & trailing-slash vdj = %+v", v)
	}
	if v := vols["dm-0"]; !v.Persistent || v.ConfiguredPoint != "/srv/lv" || v.MountPoint != "/srv/lv" || strings.Join(v.Actions, ",") != "remount,unmount,reformat" {
		t.Fatalf("mapper symlink dm-0 = %+v", v)
	}
	if v := vols["vdi"]; !v.Persistent || v.ConfiguredPoint != "/srv/pics" {
		t.Fatalf("by-uuid vdi = %+v", v)
	}
	if v := vols["vdc"]; !v.Persistent || v.ConfiguredPoint != "/var/empty" {
		t.Fatalf("partuuid symlink vdc = %+v", v)
	}
	// vdj with trailing slash /archive/ in fstab can still mount cleanly to /archive.
	if res, err := h.tool.Mount(h.request("vdj", "/archive")); err != nil || !res.Persistent {
		t.Fatalf("mount vdj to normalized /archive: %+v %v", res, err)
	}
	// Moving dm-0 updates /dev/mapper/vg-data line in-place to UUID=lv-uuid /data/lv.
	vdm := h.volumes()["dm-0"]
	if res, err := h.tool.Mount(proto.DiskMountPayload{
		Device: vdm.Device, Size: vdm.Size, UUID: vdm.UUID, Action: "remount", MountPoint: "/data/lv", Persistent: true,
	}); err != nil || !res.Persistent || res.MountPoint != "/data/lv" {
		t.Fatalf("move dm-0: %+v %v", res, err)
	}
	if strings.Contains(h.read("fstab"), "/dev/mapper/vg-data") || !strings.Contains(h.read("fstab"), "UUID=lv-uuid /data/lv xfs defaults,nofail 0 0\n") {
		t.Fatalf("dm-0 fstab not migrated:\n%s", h.read("fstab"))
	}

	// Unrelated fstab entries (PARTUUID of another disk or NFS share) at the current mount point
	// must NEVER be claimed, overwritten, or deleted, and must block conflicting persistence/in-place targets.
	for _, spec := range []string{"PARTUUID=other-part", "10.0.0.5:/export/pics"} {
		h2 := newFakeHost(t)
		origFstab := fmt.Sprintf("# comment\nUUID=root-uuid / xfs defaults 0 0\n%s /srv/pics xfs defaults 0 0\n", spec)
		h2.write("fstab", origFstab)
		v := h2.volumes()["vdi"]
		if v.Persistent {
			t.Fatalf("vdi falsely claimed unrelated fstab entry %s: %+v", spec, v)
		}
		// In-place remount and in-place reformat refuse because /srv/pics belongs to another fstab device.
		if _, err := h2.tool.Mount(proto.DiskMountPayload{
			Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/srv/pics", Persistent: false,
		}); err == nil || !strings.Contains(err.Error(), "配置了其它设备") {
			t.Fatalf("remount conflict on %s: %v", spec, err)
		}
		if _, err := h2.tool.Mount(proto.DiskMountPayload{
			Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/srv/pics", FSType: "xfs", Confirm: "vdi", Persistent: true,
		}); err == nil || !strings.Contains(err.Error(), "配置了其它设备") {
			t.Fatalf("reformat conflict on %s: %v", spec, err)
		}
		// Unmounting vdi does NOT delete the unrelated fstab entry.
		if res, err := h2.tool.Mount(proto.DiskMountPayload{
			Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "unmount", Persistent: false,
		}); err != nil || !res.Unmounted || h2.read("fstab") != origFstab {
			t.Fatalf("unmount altered unrelated fstab %s:\n%s", spec, h2.read("fstab"))
		}
	}
}

func TestDiskReadOnlyRollbackMultiLevelCleanupAndPostMkfsStaleFstabRemoval(t *testing.T) {
	skipOnWindows(t)
	// 1. Read-only mount rollback preserves "-o ro" and cleans up all newly created ancestor directories.
	h := newFakeHost(t)
	h.write("mountinfo", "21 1 253:2 / / rw - xfs /dev/vda2 rw\n40 21 253:128 / /srv/pics ro - xfs /dev/vdi ro\n")
	v := h.volumes()["vdi"]
	if !v.MountReadOnly {
		t.Fatal("expected vdi MountReadOnly")
	}
	h.failing["mount -t xfs /dev/vdi /newparent/newchild"] = errors.New("mount denied")
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "remount", MountPoint: "/newparent/newchild", Persistent: false,
	}); err == nil || !strings.Contains(err.Error(), "已自动挂回原目录 /srv/pics") {
		t.Fatalf("ro move rollback err = %v", err)
	}
	delete(h.failing, "mount -t xfs /dev/vdi /newparent/newchild")
	if !strings.Contains(strings.Join(h.commands, "\n"), "mount -t xfs -o ro /dev/vdi /srv/pics") || !h.volumes()["vdi"].MountReadOnly {
		t.Fatalf("rollback did not preserve -o ro: %v", h.commands)
	}
	if exists(filepath.Join(h.tool.root, "newparent")) {
		t.Fatal("orphan parent directory /newparent was not cleaned up")
	}

	// Reformat pre-mkfs exclusive failure on a read-only mount also rolls back with "-o ro".
	h.commands = nil
	h.busy["/dev/vdi"] = true
	v = h.volumes()["vdi"]
	if _, err := h.tool.Mount(proto.DiskMountPayload{
		Device: v.Device, Size: v.Size, UUID: v.UUID, Action: "reformat", MountPoint: "/srv/pics", FSType: "xfs", Confirm: "vdi", Persistent: false,
	}); err == nil || !strings.Contains(err.Error(), "已自动挂回原目录 /srv/pics") {
		t.Fatalf("ro reformat exclusive err = %v", err)
	}
	delete(h.busy, "/dev/vdi")
	if !strings.Contains(strings.Join(h.commands, "\n"), "mount -t xfs -o ro /dev/vdi /srv/pics") || !h.volumes()["vdi"].MountReadOnly {
		t.Fatalf("reformat rollback did not preserve -o ro: %v", h.commands)
	}

	// 2. Post-mkfs mount failure backs up & removes the now-invalid old fstab entry and cleans up multi-level dirs.
	h2 := newFakeHost(t)
	// Make fstab a symlink to real_fstab with 0640 mode to verify atomic symlink-safe replacement as well.
	realFstab := filepath.Join(h2.tool.root, "etc_fstab_real")
	initialFstab := "# comment\nUUID=root-uuid / xfs defaults 0 0\nUUID=vdi-uuid /srv/pics xfs defaults 0 0\n"
	if err := os.WriteFile(realFstab, []byte(initialFstab), 0o640); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(h2.tool.fstab)
	if err := os.Symlink(realFstab, h2.tool.fstab); err != nil {
		t.Fatal(err)
	}
	v2 := h2.volumes()["vdi"]
	h2.failing["mount -t xfs /dev/vdi /freshparent/freshchild"] = errors.New("corrupt superblock")
	_, err := h2.tool.Mount(proto.DiskMountPayload{
		Device: v2.Device, Size: v2.Size, UUID: v2.UUID, Action: "reformat", MountPoint: "/freshparent/freshchild", FSType: "xfs", Confirm: "vdi", Persistent: true,
	})
	if err == nil || !strings.Contains(err.Error(), "原 /etc/fstab 中的开机挂载配置已备份并移除") {
		t.Fatalf("post-mkfs mount failure err = %v", err)
	}
	if exists(filepath.Join(h2.tool.root, "freshparent")) {
		t.Fatal("multi-level target directory /freshparent was not cleaned up after post-mkfs failure")
	}
	if got := h2.read("etc_fstab_real"); strings.Contains(got, "vdi-uuid") || !strings.Contains(got, "UUID=root-uuid") {
		t.Fatalf("stale UUID was not removed from real fstab:\n%s", got)
	}
	if info, err := os.Lstat(h2.tool.fstab); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("fstab symlink was broken: %v %v", info, err)
	}
	if info, err := os.Stat(realFstab); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("real fstab permissions changed: %v %v", info, err)
	}
}
