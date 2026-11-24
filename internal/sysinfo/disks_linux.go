//go:build linux

package sysinfo

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func readPhysicalDisks() []PhysicalDisk {
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return nil
	}
	var disks []PhysicalDisk
	for _, entry := range entries {
		name := entry.Name()
		if !physicalBlockName(name) {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/sys/block", name, "size"))
		if err != nil {
			continue
		}
		sectors, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		if err != nil || sectors == 0 || sectors > ^uint64(0)/512 {
			continue
		}
		disks = append(disks, PhysicalDisk{Name: name, Size: sectors * 512})
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Name < disks[j].Name })
	return disks
}

func physicalBlockName(name string) bool {
	if name == "" || strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "zram") || strings.HasPrefix(name, "dm-") || strings.HasPrefix(name, "md") || strings.HasPrefix(name, "sr") || strings.HasPrefix(name, "fd") {
		return false
	}
	return true
}
