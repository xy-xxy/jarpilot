//go:build windows

package sysinfo

import "time"

func cpuTimes() (idle, total time.Duration, ok bool) {
	i, kernel, user, ok := getSystemTimes()
	// Units of 100 ns; kernel time includes idle time.
	return time.Duration(i) * 100, time.Duration(kernel+user) * 100, ok && kernel+user > 0
}

func memHeadroom() (uint64, bool) {
	total, used := commitInfo()
	if total == 0 {
		return 0, false
	}
	return total - used, true
}

func pathUsage(path string) (MountUsage, bool) {
	total, used := diskInfo(path)
	if total == 0 || used > total {
		return MountUsage{}, false
	}
	return MountUsage{Path: path, Total: total, Used: used, Available: total - used}, true
}
