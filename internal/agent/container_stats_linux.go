//go:build linux

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var cgroupRoot = "/sys/fs/cgroup"

// cgroupDir returns the directory of a process's control group: controller ""
// is the unified hierarchy (v2), otherwise the v1 hierarchy of that controller.
func cgroupDir(pid int, controller string) string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return ""
	}
	return cgroupDirFrom(string(data), controller)
}

func cgroupDirFrom(content, controller string) string {
	for _, line := range strings.Split(content, "\n") {
		parts := strings.SplitN(line, ":", 3)
		// "/" is the whole machine, not a container.
		if len(parts) != 3 || parts[2] == "/" || strings.Contains(parts[2], "..") {
			continue
		}
		if controller == "" {
			if parts[0] == "0" && parts[1] == "" {
				return filepath.Join(cgroupRoot, parts[2])
			}
			continue
		}
		for _, name := range strings.Split(parts[1], ",") {
			if name == controller {
				return filepath.Join(cgroupRoot, parts[1], parts[2])
			}
		}
	}
	return ""
}

func readCgroupNumber(path string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return value, err == nil
}

func readCgroupField(path, field string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if parts := strings.Fields(line); len(parts) == 2 && parts[0] == field {
			value, err := strconv.ParseUint(parts[1], 10, 64)
			return value, err == nil
		}
	}
	return 0, false
}

// containerMemory is what "docker stats" shows: without reclaimable file cache.
func containerMemory(pid int) uint64 {
	if dir := cgroupDir(pid, ""); dir != "" {
		if used, ok := readCgroupNumber(filepath.Join(dir, "memory.current")); ok {
			if cache, ok := readCgroupField(filepath.Join(dir, "memory.stat"), "inactive_file"); ok && cache < used {
				used -= cache
			}
			return used
		}
	}
	if dir := cgroupDir(pid, "memory"); dir != "" {
		if used, ok := readCgroupNumber(filepath.Join(dir, "memory.usage_in_bytes")); ok {
			if cache, ok := readCgroupField(filepath.Join(dir, "memory.stat"), "total_inactive_file"); ok && cache < used {
				used -= cache
			}
			return used
		}
	}
	return procRSS(pid)
}

func containerCPUTime(pid int) (time.Duration, bool) {
	if dir := cgroupDir(pid, ""); dir != "" {
		if usage, ok := readCgroupField(filepath.Join(dir, "cpu.stat"), "usage_usec"); ok {
			return time.Duration(usage) * time.Microsecond, true
		}
	}
	if dir := cgroupDir(pid, "cpuacct"); dir != "" {
		if usage, ok := readCgroupNumber(filepath.Join(dir, "cpuacct.usage")); ok {
			return time.Duration(usage), true
		}
	}
	return procCPUTime(pid)
}

// containerHostPID reports whether a container's main process is visible here.
func containerHostPID(pid int) bool { return pid > 0 }
