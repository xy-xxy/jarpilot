//go:build darwin

package sysinfo

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"sort"
)

func readPhysicalDisks() []PhysicalDisk {
	data, err := exec.Command("diskutil", "list", "-plist", "physical").Output()
	if err != nil {
		return nil
	}
	convert := exec.Command("plutil", "-convert", "json", "-o", "-", "-")
	convert.Stdin = bytes.NewReader(data)
	jsonData, err := convert.Output()
	if err != nil {
		return nil
	}
	return parseDarwinPhysicalDisks(jsonData)
}

func parseDarwinPhysicalDisks(jsonData []byte) []PhysicalDisk {
	var result struct {
		AllDisksAndPartitions []struct {
			DeviceIdentifier string
			Size             uint64
		}
	}
	if json.Unmarshal(jsonData, &result) != nil {
		return nil
	}
	var disks []PhysicalDisk
	for _, item := range result.AllDisksAndPartitions {
		if item.DeviceIdentifier != "" && item.Size > 0 {
			disks = append(disks, PhysicalDisk{Name: item.DeviceIdentifier, Size: item.Size})
		}
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Name < disks[j].Name })
	return disks
}
