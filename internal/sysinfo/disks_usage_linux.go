//go:build linux

package sysinfo

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type linuxMountInfo struct {
	device string
	path   string
}

func parseLinuxMountInfo(data []byte) []linuxMountInfo {
	var mounts []linuxMountInfo
	replacer := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || !strings.Contains(fields[2], ":") || !strings.HasPrefix(fields[4], "/") {
			continue
		}
		mounts = append(mounts, linuxMountInfo{device: fields[2], path: replacer.Replace(fields[4])})
	}
	return mounts
}

func linuxPhysicalBlock(path string) string {
	index := strings.Index(filepath.ToSlash(path), "/block/")
	if index < 0 {
		return ""
	}
	part := strings.SplitN(filepath.ToSlash(path)[index+len("/block/"):], "/", 2)[0]
	if !physicalBlockName(part) {
		return ""
	}
	return part
}

func linuxMountPhysicalDisk(sysRoot, device string, visited map[string]bool) string {
	if visited[device] || strings.ContainsAny(device, `/\`) || device == "" {
		return ""
	}
	visited[device] = true
	resolved, err := filepath.EvalSymlinks(filepath.Join(sysRoot, "dev", "block", device))
	if err != nil {
		return ""
	}
	block := linuxPhysicalBlock(resolved)
	if block != "" {
		return block
	}
	virtual := filepath.Base(resolved)
	slaves, err := os.ReadDir(filepath.Join(sysRoot, "block", virtual, "slaves"))
	if err != nil || len(slaves) == 0 {
		return ""
	}
	var physical string
	for _, slave := range slaves {
		path, err := filepath.EvalSymlinks(filepath.Join(sysRoot, "class", "block", slave.Name()))
		if err != nil {
			return ""
		}
		disk := linuxPhysicalBlock(path)
		if disk == "" {
			deviceID, err := os.ReadFile(filepath.Join(sysRoot, "class", "block", slave.Name(), "dev"))
			if err != nil {
				return ""
			}
			disk = linuxMountPhysicalDisk(sysRoot, strings.TrimSpace(string(deviceID)), visited)
		}
		if disk == "" || physical != "" && physical != disk {
			return ""
		}
		physical = disk
	}
	return physical
}

func populatePhysicalDiskUsage(disks []PhysicalDisk) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil || len(disks) == 0 {
		return
	}
	known := make(map[string]int, len(disks))
	for index, disk := range disks {
		known[disk.Name] = index
	}
	seen := make(map[string]bool)
	used := make(map[string]uint64)
	for _, mount := range parseLinuxMountInfo(data) {
		if seen[mount.device] {
			continue
		}
		disk := linuxMountPhysicalDisk("/sys", mount.device, make(map[string]bool))
		if _, ok := known[disk]; !ok {
			continue
		}
		var stat syscall.Statfs_t
		if err := syscall.Statfs(mount.path, &stat); err != nil || stat.Blocks < stat.Bfree || stat.Bsize <= 0 {
			continue
		}
		seen[mount.device] = true
		used[disk] += (stat.Blocks - stat.Bfree) * uint64(stat.Bsize)
	}
	for name, value := range used {
		index := known[name]
		usedValue := value
		disks[index].Used = &usedValue
	}
}
