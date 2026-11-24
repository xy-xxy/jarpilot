//go:build windows

package sysinfo

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetTCPStatisticsEx = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetTcpStatisticsEx")

// Windows keeps no load average.
func loadAverage() []float64 { return nil }

func swapInfo() (total, used uint64) { return 0, 0 }

// commitInfo reports the system commit charge: physical memory plus page files.
func commitInfo() (total, used uint64) {
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r == 0 || m.TotalPageFile < m.AvailPageFile {
		return 0, 0
	}
	return m.TotalPageFile, m.TotalPageFile - m.AvailPageFile
}

// tcpStats reads MIB_TCPSTATS (15 DWORDs); the ninth is dwCurrEstab.
func tcpStats() *TCPStats {
	if procGetTCPStatisticsEx.Find() != nil {
		return nil
	}
	stats, found := &TCPStats{TimeWait: -1}, false
	for _, family := range []uintptr{windows.AF_INET, windows.AF_INET6} {
		var row [15]uint32
		if r, _, _ := procGetTCPStatisticsEx.Call(uintptr(unsafe.Pointer(&row[0])), family); r == 0 {
			stats.Established += int(row[8])
			found = true
		}
	}
	if !found {
		return nil
	}
	return stats
}

func readMounts() []MountUsage {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var list []MountUsage
	for index := 0; index < 26; index++ {
		if mask&(1<<uint(index)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+index)
		pointer, err := windows.UTF16PtrFromString(root)
		if err != nil || windows.GetDriveType(pointer) != windows.DRIVE_FIXED {
			continue
		}
		var volume [128]uint16
		if windows.GetVolumeNameForVolumeMountPoint(pointer, &volume[0], uint32(len(volume))) == nil {
			id := windows.UTF16ToString(volume[:])
			if seen[id] {
				continue
			}
			seen[id] = true
		}
		total, used := diskInfo(root)
		if total == 0 || used > total {
			continue
		}
		list = append(list, MountUsage{Path: root[:2], Total: total, Used: used, Available: total - used})
	}
	return list
}
