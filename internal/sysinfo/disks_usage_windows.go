//go:build windows

package sysinfo

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/windows"
)

const ioctlVolumeGetVolumeDiskExtents = 0x00560000

func volumePhysicalDiskNumber(letter byte) (uint32, bool) {
	path, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\%c:`, letter))
	if err != nil {
		return 0, false
	}
	handle, err := windows.CreateFile(path, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(handle)
	var extents [32]byte
	var returned uint32
	if err := windows.DeviceIoControl(handle, ioctlVolumeGetVolumeDiskExtents, nil, 0, &extents[0], uint32(len(extents)), &returned, nil); err != nil || returned < 24 {
		return 0, false
	}
	if binary.LittleEndian.Uint32(extents[:4]) != 1 {
		return 0, false // Spanned volumes cannot be attributed to one physical disk.
	}
	return binary.LittleEndian.Uint32(extents[8:12]), true
}

func populatePhysicalDiskUsage(disks []PhysicalDisk) {
	if len(disks) == 0 {
		return
	}
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return
	}
	known := make(map[string]int, len(disks))
	for index, disk := range disks {
		known[disk.Name] = index
	}
	seen := make(map[string]bool)
	used := make(map[string]uint64)
	for index := 0; index < 26; index++ {
		if mask&(1<<uint(index)) == 0 {
			continue
		}
		letter := byte('A' + index)
		root := fmt.Sprintf("%c:\\", letter)
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil || windows.GetDriveType(rootPtr) != windows.DRIVE_FIXED {
			continue
		}
		var volume [128]uint16
		if err := windows.GetVolumeNameForVolumeMountPoint(rootPtr, &volume[0], uint32(len(volume))); err != nil {
			continue
		}
		volumeID := windows.UTF16ToString(volume[:])
		if seen[volumeID] {
			continue
		}
		diskNumber, ok := volumePhysicalDiskNumber(letter)
		if !ok {
			continue
		}
		name := fmt.Sprintf("磁盘 %d", diskNumber)
		if _, ok := known[name]; !ok {
			continue
		}
		total, volumeUsed := diskInfo(root)
		if total == 0 {
			continue
		}
		seen[volumeID] = true
		used[name] += volumeUsed
	}
	for name, value := range used {
		index := known[name]
		usedValue := value
		disks[index].Used = &usedValue
	}
}
