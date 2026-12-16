//go:build darwin

package sysinfo

import (
	"time"

	"golang.org/x/sys/unix"
)

func cpuTimes() (idle, total time.Duration, ok bool) { return 0, 0, false }

func memHeadroom() (uint64, bool) { return 0, false }

func pathUsage(path string) (MountUsage, bool) {
	var stat unix.Statfs_t
	if unix.Statfs(path, &stat) != nil || stat.Blocks == 0 || stat.Blocks < stat.Bfree {
		return MountUsage{}, false
	}
	size := uint64(stat.Bsize)
	return MountUsage{Path: path, Total: stat.Blocks * size, Used: (stat.Blocks - stat.Bfree) * size, Available: stat.Bavail * size}, true
}
