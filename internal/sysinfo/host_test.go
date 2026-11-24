package sysinfo

import (
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestParseLinuxFilesystemsKeepsWritableLocalOnes(t *testing.T) {
	data := `22 1 253:0 / / rw,relatime shared:1 - xfs /dev/mapper/root rw,attr2
23 22 0:20 / /proc rw - proc proc rw
24 22 0:21 / /dev/shm rw - tmpfs tmpfs rw
25 22 8:1 / /boot rw - ext4 /dev/sda1 rw
26 22 8:17 / /data rw - ext4 /dev/sdb1 rw
27 22 8:17 /bind /data/very/long/bind rw - ext4 /dev/sdb1 rw
28 22 8:17 / /d rw - ext4 /dev/sdb1 rw
29 22 0:50 / /mnt/nfs rw - nfs4 10.0.0.1:/export rw
30 22 0:51 / /mnt/cifs rw - cifs //10.0.0.1/share rw
31 22 8:33 / /mnt/fuse rw - fuseblk /dev/sdc1 rw
32 22 7:0 / /snap/core/1 ro - squashfs /dev/loop0 ro
33 22 11:0 / /media/cd rw - iso9660 /dev/sr0 ro
34 22 8:49 / /readonly rw - ext4 /dev/sdd1 ro
35 22 8:50 / /readonly2 ro,relatime - ext4 /dev/sdd2 rw
36 22 0:60 / /pool rw - btrfs /dev/sde rw
37 22 0:61 / /tank rw - zfs tank rw
38 22 0:62 / /var/lib/docker/overlay2/x/merged rw - overlay overlay rw
39 22 253:5 / /var/lib/docker/devicemapper/mnt/x rw - ext4 /dev/dm-5 rw
40 22 253:6 / /var/lib/docker rw - xfs /dev/dm-6 rw
41 22 8:65 / /with\040space rw - xfs /dev/sdf1 rw
42 22 8:81 / /hidden rw - xfs /dev/sdg1 rw
43 22 0:70 / /hidden rw - tmpfs tmpfs rw
44 22 8:97 / /run/media/u/usb rw - vfat /dev/sdh1 rw
broken line
45 22 8:98 / /nosep rw ext4 /dev/sdi1 rw
`
	got := map[string]string{}
	for _, fs := range parseLinuxFilesystems(data) {
		got[fs.path] = fs.device + " " + fs.kind
	}
	want := map[string]string{"/": "253:0 xfs", "/boot": "8:1 ext4", "/d": "8:17 ext4", "/pool": "0:60 btrfs", "/tank": "0:61 zfs", "/var/lib/docker": "253:6 xfs", "/with space": "8:65 xfs"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filesystems:\n got %v\nwant %v", got, want)
	}
}

func TestParseLinuxFilesystemsContainerRoot(t *testing.T) {
	got := parseLinuxFilesystems("1 0 0:33 / / rw - overlay overlay rw\n2 1 0:34 / /merged rw - overlay overlay rw\n")
	if len(got) != 1 || got[0].path != "/" {
		t.Fatalf("container root: %+v", got)
	}
	if got := parseLinuxFilesystems("1 0 0:2 / / rw - tmpfs tmpfs rw\n2 1 0:3 / /x rw - nfs a:/b rw\n"); len(got) != 0 {
		t.Fatalf("diskless root: %+v", got)
	}
}

func TestFullestMountComesFirst(t *testing.T) {
	list := fullestFirst([]MountUsage{
		{Path: "/", Used: 10, Available: 90},
		{Path: "/data", Used: 92, Available: 8},
		{Path: "/reserved", Total: 100, Used: 95, Available: 0}, // root-reserved blocks: df says 100 %
		{Path: "/inodes", Used: 1, Available: 99, InodePercent: 97},
		{Path: "/empty"},
	})
	var order []string
	for _, m := range list {
		order = append(order, m.Path)
	}
	if want := []string{"/reserved", "/inodes", "/data", "/", "/empty"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order: %v", order)
	}
	if many := fullestFirst(make([]MountUsage, 40)); len(many) != maxReportedMounts {
		t.Fatalf("mounts are not limited: %d", len(many))
	}
}

func TestParseLoadavg(t *testing.T) {
	if got := parseLoadavg("0.52 1.40 12.35 2/345 6789\n"); !reflect.DeepEqual(got, []float64{.52, 1.4, 12.35}) {
		t.Fatalf("load: %v", got)
	}
	for _, bad := range []string{"", "1.0 2.0", "a b c", "-1 2 3"} {
		if got := parseLoadavg(bad); got != nil {
			t.Fatalf("%q parsed as %v", bad, got)
		}
	}
}

func TestParseMeminfoSwap(t *testing.T) {
	total, used := parseMeminfoSwap("MemTotal: 16 kB\nSwapCached: 5 kB\nSwapTotal:       2097148 kB\nSwapFree:        1048576 kB\n")
	if total != 2097148*1024 || used != 1048572*1024 {
		t.Fatalf("swap: %d %d", total, used)
	}
	if total, used := parseMeminfoSwap("SwapTotal: 0 kB\nSwapFree: 0 kB\n"); total != 0 || used != 0 {
		t.Fatalf("no swap: %d %d", total, used)
	}
}

func TestParseLinuxTCP(t *testing.T) {
	snmp := "Ip: Forwarding DefaultTTL\nIp: 1 64\nTcp: RtoAlgorithm RtoMin RtoMax MaxConn ActiveOpens PassiveOpens AttemptFails EstabResets CurrEstab InSegs\nTcp: 1 200 120000 -1 5 6 7 8 128 900\nUdp: InDatagrams\nUdp: 1\n"
	got := parseLinuxTCP(snmp, "sockets: used 300\nTCP: inuse 40 orphan 0 tw 35 alloc 60 mem 3\nUDP: inuse 2 mem 1\n")
	if got == nil || got.Established != 128 || got.TimeWait != 35 {
		t.Fatalf("tcp: %+v", got)
	}
	if got := parseLinuxTCP(snmp, ""); got == nil || got.TimeWait != -1 {
		t.Fatalf("missing sockstat: %+v", got)
	}
	for _, bad := range []string{"", "Tcp: CurrEstab\n", "Tcp: A B\nTcp: 1 2\n", "Tcp: A CurrEstab\nTcp: 1\n"} {
		if got := parseLinuxTCP(bad, "TCP: tw 3\n"); got != nil {
			t.Fatalf("%q parsed as %+v", bad, got)
		}
	}
}

func TestMachineRatesAreSharedBetweenViewers(t *testing.T) {
	dir := t.TempDir()
	collectMachineMetrics(dir)
	machineMetrics.Lock()
	first := machineMetrics.at
	machineMetrics.lastNet = &NetworkIO{ReceiveBPS: 42, Sampled: true}
	machineMetrics.Unlock()
	_, net := collectMachineMetrics(dir)
	if net == nil || net.ReceiveBPS != 42 || !net.Sampled {
		t.Fatalf("a second viewer lost the sampled rate: %+v", net)
	}
	net.ReceiveBPS = 0
	machineMetrics.Lock()
	defer machineMetrics.Unlock()
	if machineMetrics.lastNet.ReceiveBPS != 42 || !machineMetrics.at.Equal(first) {
		t.Fatal("the shared sample was changed by a viewer")
	}
}

func TestCollectReportsHost(t *testing.T) {
	before := time.Now().UnixMilli()
	info := Collect(t.TempDir())
	if info.TimeMS < before || info.TimeMS > time.Now().UnixMilli() {
		t.Fatalf("time: %d", info.TimeMS)
	}
	if len(info.Mounts) == 0 || info.Mounts[0].Path == "" || info.Mounts[0].percent() < 0 || info.Mounts[0].percent() > 100 {
		t.Fatalf("mounts: %+v", info.Mounts)
	}
	if info.SwapUsed > info.SwapTotal || info.CommitUsed > info.CommitTotal {
		t.Fatalf("swap or commit: %+v", info)
	}
	if runtime.GOOS == "windows" {
		if info.Load != nil || info.CommitTotal == 0 || info.TCP == nil {
			t.Fatalf("windows: %+v", info)
		}
		return
	}
	if len(info.Load) != 3 || info.Load[0] < 0 || info.Load[0] > 10000 {
		t.Fatalf("load: %v", info.Load)
	}
	if runtime.GOOS == "linux" && (info.TCP == nil || info.TCP.Established < 0) {
		t.Fatalf("tcp: %+v", info.TCP)
	}
}
