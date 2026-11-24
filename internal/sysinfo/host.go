package sysinfo

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MountUsage is one writable local filesystem. Available is what an
// unprivileged process can still use, as df reports it.
type MountUsage struct {
	Path         string  `json:"path"`
	Total        uint64  `json:"total"`
	Used         uint64  `json:"used"`
	Available    uint64  `json:"available"`
	InodePercent float64 `json:"inode_percent,omitempty"`
}

// TCPStats counts connections of the whole machine. Established includes
// CLOSE_WAIT; TimeWait is -1 when the platform does not report it.
type TCPStats struct {
	Established int `json:"established"`
	TimeWait    int `json:"time_wait"`
}

const maxReportedMounts = 8

var mountCache struct {
	sync.Mutex
	at     time.Time
	mounts []MountUsage
}

func mounts() []MountUsage {
	mountCache.Lock()
	defer mountCache.Unlock()
	if mountCache.at.IsZero() || time.Since(mountCache.at) > 10*time.Second {
		mountCache.mounts = fullestFirst(readMounts())
		mountCache.at = time.Now()
	}
	return append([]MountUsage(nil), mountCache.mounts...)
}

func (m MountUsage) percent() float64 {
	percent := m.InodePercent
	if room := m.Used + m.Available; room > 0 {
		if space := float64(m.Used) / float64(room) * 100; space > percent {
			percent = space
		}
	}
	return percent
}

func fullestFirst(list []MountUsage) []MountUsage {
	sort.SliceStable(list, func(i, j int) bool { return list[i].percent() > list[j].percent() })
	if len(list) > maxReportedMounts {
		list = list[:maxReportedMounts]
	}
	return list
}

type linuxFilesystem struct {
	device, kind, path string
}

// parseLinuxFilesystems picks the filesystems whose free space matters from
// /proc/self/mountinfo: writable, local, one entry per device. Network and
// FUSE mounts are left out because asking them for usage can hang.
func parseLinuxFilesystems(data string) []linuxFilesystem {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var mounted []linuxFilesystem
	at := map[string]int{} // a later mount on the same path hides the earlier one
	for _, line := range strings.Split(data, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		mount, source := strings.Fields(left), strings.Fields(right)
		if !ok || len(mount) < 6 || len(source) < 2 || !strings.HasPrefix(mount[4], "/") {
			continue
		}
		fs := linuxFilesystem{device: mount[2], kind: source[0], path: unescape.Replace(mount[4])}
		if !countsTowardsUsage(fs, mount[5], source[len(source)-1]) {
			fs.device = ""
		}
		if index, seen := at[fs.path]; seen {
			mounted[index] = fs
			continue
		}
		at[fs.path] = len(mounted)
		mounted = append(mounted, fs)
	}
	var result []linuxFilesystem
	byDevice := map[string]int{}
	for _, fs := range mounted {
		if fs.device == "" {
			continue
		}
		index, seen := byDevice[fs.device]
		if !seen {
			byDevice[fs.device] = len(result)
			result = append(result, fs)
		} else if len(fs.path) < len(result[index].path) {
			result[index] = fs // bind mounts: keep the shortest path
		}
	}
	return result
}

func countsTowardsUsage(fs linuxFilesystem, mountOptions, superOptions string) bool {
	if hasMountOption(mountOptions, "ro") || hasMountOption(superOptions, "ro") {
		return false
	}
	major, _, ok := strings.Cut(fs.device, ":")
	if !ok || strings.HasPrefix(fs.kind, "fuse") {
		return false
	}
	switch fs.kind {
	case "squashfs", "iso9660", "udf", "erofs", "cramfs":
		return false
	case "btrfs", "zfs":
	case "overlay":
		if fs.path != "/" { // the Agent's own root inside a container
			return false
		}
	default:
		if major == "0" { // tmpfs, proc, nfs, cifs, autofs …
			return false
		}
	}
	for _, prefix := range []string{"/proc/", "/sys/", "/dev/", "/run/", "/snap/", "/var/lib/docker/", "/var/lib/containers/", "/var/lib/kubelet/"} {
		if strings.HasPrefix(fs.path, prefix) {
			return false
		}
	}
	return true
}

func hasMountOption(options, want string) bool {
	for _, option := range strings.Split(options, ",") {
		if option == want {
			return true
		}
	}
	return false
}

func parseLoadavg(data string) []float64 {
	fields := strings.Fields(data)
	if len(fields) < 3 {
		return nil
	}
	load := make([]float64, 0, 3)
	for _, field := range fields[:3] {
		value, err := strconv.ParseFloat(field, 64)
		if err != nil || value < 0 {
			return nil
		}
		load = append(load, value)
	}
	return load
}

func parseMeminfoSwap(data string) (total, used uint64) {
	var free uint64
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "SwapTotal:":
			total = value * 1024
		case "SwapFree:":
			free = value * 1024
		}
	}
	if total >= free {
		used = total - free
	}
	return
}

// parseLinuxTCP reads CurrEstab from /proc/net/snmp (IPv4 and IPv6 share it)
// and the TIME_WAIT count from /proc/net/sockstat.
func parseLinuxTCP(snmp, sockstat string) *TCPStats {
	stats := &TCPStats{Established: -1, TimeWait: -1}
	var names []string
	for _, line := range strings.Split(snmp, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "Tcp:" {
			continue
		}
		if names == nil {
			names = fields
			continue
		}
		for i, name := range names {
			if name == "CurrEstab" && i < len(fields) {
				if value, err := strconv.Atoi(fields[i]); err == nil {
					stats.Established = value
				}
			}
		}
		break
	}
	for _, line := range strings.Split(sockstat, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "TCP:" {
			continue
		}
		for i := 1; i+1 < len(fields); i += 2 {
			if fields[i] == "tw" {
				if value, err := strconv.Atoi(fields[i+1]); err == nil {
					stats.TimeWait = value
				}
			}
		}
	}
	if stats.Established < 0 {
		return nil
	}
	return stats
}
