//go:build windows

package sysinfo

import (
	"encoding/binary"
	"fmt"
	"net"

	"golang.org/x/sys/windows"
)

const ioctlDiskPerformance = 0x00070020

func readDiskCounters(_ string) (diskCounters, bool) {
	var total diskCounters
	total.device = "物理磁盘"
	count := 0
	for index := 0; index < 16; index++ {
		name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, index))
		if err != nil {
			continue
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		var value [96]byte
		var returned uint32
		err = windows.DeviceIoControl(h, ioctlDiskPerformance, nil, 0, &value[0], uint32(len(value)), &returned, nil)
		windows.CloseHandle(h)
		if err != nil || returned < 48 {
			continue
		}
		total.readBytes += binary.LittleEndian.Uint64(value[0:8])
		total.writeBytes += binary.LittleEndian.Uint64(value[8:16])
		total.reads += uint64(binary.LittleEndian.Uint32(value[40:44]))
		total.writes += uint64(binary.LittleEndian.Uint32(value[44:48]))
		total.readTimeMS += binary.LittleEndian.Uint64(value[16:24]) / 10000
		total.writeTimeMS += binary.LittleEndian.Uint64(value[24:32]) / 10000
		count++
	}
	return total, count > 0
}

func readNetworkCounters() (networkCounters, bool) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return networkCounters{}, false
	}
	var total networkCounters
	total.dropsAvailable = true
	count := 0
	for _, nic := range interfaces {
		if nic.Flags&net.FlagLoopback != 0 || nic.Flags&net.FlagUp == 0 {
			continue
		}
		row := windows.MibIfRow{Index: uint32(nic.Index)}
		if windows.GetIfEntry(&row) != nil {
			continue
		}
		total.receiveBytes += uint64(row.InOctets)
		total.sendBytes += uint64(row.OutOctets)
		total.receiveErrors += uint64(row.InErrors)
		total.sendErrors += uint64(row.OutErrors)
		total.receiveDrops += uint64(row.InDiscards)
		total.sendDrops += uint64(row.OutDiscards)
		count++
	}
	return total, count > 0
}

func readIOPressure() (float64, float64, bool) { return 0, 0, false }
