//go:build darwin

package sysinfo

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"regexp"
)

var darwinWholeDiskPattern = regexp.MustCompile(`^disk[0-9]+`)

func parseDarwinAPFSUsage(jsonData []byte, disks []PhysicalDisk) {
	var result struct {
		Containers []struct {
			CapacityCeiling uint64
			CapacityFree    uint64
			PhysicalStores  []struct {
				DeviceIdentifier string
			}
		}
	}
	if json.Unmarshal(jsonData, &result) != nil {
		return
	}
	known := make(map[string]int, len(disks))
	for index, disk := range disks {
		known[disk.Name] = index
	}
	used := make(map[string]uint64)
	for _, container := range result.Containers {
		if len(container.PhysicalStores) != 1 || container.CapacityCeiling == 0 || container.CapacityCeiling < container.CapacityFree {
			continue
		}
		name := darwinWholeDiskPattern.FindString(container.PhysicalStores[0].DeviceIdentifier)
		if _, ok := known[name]; !ok {
			continue
		}
		used[name] += container.CapacityCeiling - container.CapacityFree
	}
	for name, value := range used {
		index := known[name]
		usedValue := value
		disks[index].Used = &usedValue
	}
}

func populatePhysicalDiskUsage(disks []PhysicalDisk) {
	if len(disks) == 0 {
		return
	}
	data, err := exec.Command("diskutil", "apfs", "list", "-plist").Output()
	if err != nil {
		return
	}
	convert := exec.Command("plutil", "-convert", "json", "-o", "-", "-")
	convert.Stdin = bytes.NewReader(data)
	jsonData, err := convert.Output()
	if err != nil {
		return
	}
	parseDarwinAPFSUsage(jsonData, disks)
}
