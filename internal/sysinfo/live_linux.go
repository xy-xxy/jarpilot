//go:build linux

package sysinfo

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// /proc/stat counts in USER_HZ, which is 100 on every architecture built for.
const procStatTick = 10 * time.Millisecond

func cpuTimes() (idle, total time.Duration, ok bool) {
	i, t := readCPUStat()
	return time.Duration(i) * procStatTick, time.Duration(t) * procStatTick, t > 0
}

func memHeadroom() (uint64, bool) {
	headroom, limited := cgroupHeadroom("/proc/self/cgroup", "/sys/fs/cgroup")
	if mode, err := os.ReadFile("/proc/sys/vm/overcommit_memory"); err == nil && strings.TrimSpace(string(mode)) == "2" {
		if data, err := os.ReadFile("/proc/meminfo"); err == nil {
			if commit, ok := parseCommitHeadroom(string(data)); ok && (!limited || commit < headroom) {
				headroom, limited = commit, true
			}
		}
	}
	return headroom, limited
}

func parseCommitHeadroom(meminfo string) (uint64, bool) {
	var limit, committed uint64
	for _, line := range strings.Split(meminfo, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "CommitLimit:":
			limit = value * 1024
		case "Committed_AS:":
			committed = value * 1024
		}
	}
	if limit == 0 {
		return 0, false
	}
	if committed >= limit {
		return 0, true
	}
	return limit - committed, true
}

// cgroupHeadroom is the least room left in the process's control group and
// those above it, for both cgroup versions. Inside a container the path in
// /proc/self/cgroup may not exist below root; the root itself is then the
// container's own group.
func cgroupHeadroom(self, root string) (uint64, bool) {
	data, err := os.ReadFile(self)
	if err != nil {
		return 0, false
	}
	var least uint64
	limited := false
	check := func(dir, limitFile, usageFile string) {
		limit, ok := readCgroupBytes(filepath.Join(dir, limitFile))
		if !ok {
			return
		}
		usage, ok := readCgroupBytes(filepath.Join(dir, usageFile))
		if !ok {
			return
		}
		var room uint64
		if usage < limit {
			room = limit - usage
		}
		if !limited || room < least {
			least, limited = room, true
		}
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(fields) != 3 {
			continue
		}
		base, limitFile, usageFile := root, "memory.max", "memory.current"
		if fields[0] != "0" || fields[1] != "" {
			if !hasMountOption(fields[1], "memory") {
				continue
			}
			base, limitFile, usageFile = filepath.Join(root, "memory"), "memory.limit_in_bytes", "memory.usage_in_bytes"
		}
		for path := filepath.Clean("/" + fields[2]); ; path = filepath.Dir(path) {
			check(filepath.Join(base, path), limitFile, usageFile)
			if path == "/" {
				break
			}
		}
	}
	return least, limited
}

// readCgroupBytes reads one counter. "max" and the huge value cgroup v1 uses
// for "no limit" are not limits.
func readCgroupBytes(path string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return value, err == nil && value < 1<<60
}

func pathUsage(path string) (MountUsage, bool) {
	var stat syscall.Statfs_t
	if syscall.Statfs(path, &stat) != nil || stat.Blocks == 0 || stat.Blocks < stat.Bfree {
		return MountUsage{}, false
	}
	size := uint64(stat.Frsize)
	if size == 0 {
		size = uint64(stat.Bsize)
	}
	return MountUsage{Path: path, Total: stat.Blocks * size, Used: (stat.Blocks - stat.Bfree) * size, Available: stat.Bavail * size}, true
}
