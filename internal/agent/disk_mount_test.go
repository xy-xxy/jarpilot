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
	t        *testing.T
	tool     *diskTool
	lsblk    string
	signed   map[string]string // device -> wipefs output
	busy     map[string]bool
	failing  map[string]error
	commands []string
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
	h := &fakeHost{t: t, lsblk: lsblkRows, signed: map[string]string{"/dev/vdf": "DEVICE OFFSET TYPE\nvdf 0x1fe gpt\n"}, busy: map[string]bool{}, failing: map[string]error{}}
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
	if err := h.failing[name]; err != nil {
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
		return "new-uuid\n", nil
	case "findmnt":
		for _, entry := range mustEntries(h) {
			if entry.spec == device {
				return entry.point + "\n", nil
			}
		}
		return "", errors.New("not found")
	case "mount":
		h.commands = append(h.commands, line)
		if err := os.WriteFile(h.tool.mountinfo, []byte(h.read("mountinfo")+fmt.Sprintf("50 21 9:9 / %s rw - %s %s rw\n", device, args[1], args[2])), 0o644); err != nil {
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
