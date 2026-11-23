//go:build windows

package sysinfo

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/windows"
)

const ioctlDiskGetLengthInfo = 0x0007405c

func readPhysicalDisks() []PhysicalDisk {
	var disks []PhysicalDisk
	for index := 0; index < 32; index++ {
		name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, index))
		if err != nil {
			continue
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		var data [8]byte
		var returned uint32
		err = windows.DeviceIoControl(h, ioctlDiskGetLengthInfo, nil, 0, &data[0], uint32(len(data)), &returned, nil)
		windows.CloseHandle(h)
		if err == nil && returned >= 8 {
			if size := binary.LittleEndian.Uint64(data[:]); size > 0 {
				disks = append(disks, PhysicalDisk{Name: fmt.Sprintf("磁盘 %d", index), Size: size})
			}
		}
	}
	return disks
}
