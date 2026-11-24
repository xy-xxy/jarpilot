//go:build darwin

package sysinfo

import (
	"encoding/binary"
	"strings"

	"golang.org/x/sys/unix"
)

func loadAverage() []float64 {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(raw) < 24 {
		return nil
	}
	scale := float64(binary.LittleEndian.Uint64(raw[16:24]))
	if scale <= 0 {
		return nil
	}
	load := make([]float64, 3)
	for i := range load {
		load[i] = float64(binary.LittleEndian.Uint32(raw[i*4:])) / scale
	}
	return load
}

func swapInfo() (total, used uint64) {
	raw, err := unix.SysctlRaw("vm.swapusage")
	if err != nil || len(raw) < 24 {
		return 0, 0
	}
	return binary.LittleEndian.Uint64(raw[0:8]), binary.LittleEndian.Uint64(raw[16:24])
}

func commitInfo() (total, used uint64) { return 0, 0 }

func tcpStats() *TCPStats { return nil }

// readMounts lists the startup volume and browsable local volumes. Every APFS
// volume of a container reports the same space, so helper volumes are skipped.
func readMounts() []MountUsage {
	count, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || count <= 0 {
		return nil
	}
	stats := make([]unix.Statfs_t, count)
	if count, err = unix.Getfsstat(stats, unix.MNT_NOWAIT); err != nil || count > len(stats) {
		return nil
	}
	var list []MountUsage
	for _, stat := range stats[:count] {
		path := unix.ByteSliceToString(stat.Mntonname[:])
		source := unix.ByteSliceToString(stat.Mntfromname[:])
		if stat.Flags&unix.MNT_LOCAL == 0 || !strings.HasPrefix(source, "/dev/") || stat.Blocks == 0 || stat.Blocks < stat.Bfree {
			continue
		}
		if path != "/" && stat.Flags&(unix.MNT_RDONLY|unix.MNT_DONTBROWSE) != 0 {
			continue
		}
		size := uint64(stat.Bsize)
		list = append(list, MountUsage{Path: path, Total: stat.Blocks * size, Used: (stat.Blocks - stat.Bfree) * size, Available: stat.Bavail * size})
	}
	return list
}
