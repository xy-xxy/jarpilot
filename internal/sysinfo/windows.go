//go:build windows

package sysinfo

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
	procGetDiskFreeSpaceExW  = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGetTickCount64       = kernel32.NewProc("GetTickCount64")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func memInfo() (total, used uint64) {
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 0, 0
	}
	return m.TotalPhys, m.TotalPhys - m.AvailPhys
}

func getSystemTimes() (idle, kernel, user uint64, ok bool) {
	var i, k, u syscall.Filetime
	r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
	if r == 0 {
		return 0, 0, 0, false
	}
	ft := func(f syscall.Filetime) uint64 {
		return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime)
	}
	return ft(i), ft(k), ft(u), true
}

func cpuPercent() float64 {
	i1, k1, u1, ok := getSystemTimes()
	if !ok {
		return -1
	}
	time.Sleep(500 * time.Millisecond)
	i2, k2, u2, ok := getSystemTimes()
	if !ok {
		return -1
	}
	// kernel 时间已包含 idle
	total := float64((k2 - k1) + (u2 - u1))
	if total <= 0 {
		return -1
	}
	busy := total - float64(i2-i1)
	if busy < 0 {
		busy = 0
	}
	return busy / total * 100
}

func uptimeSec() int64 {
	r, _, _ := procGetTickCount64.Call()
	if r == 0 {
		return -1
	}
	return int64(r / 1000)
}

func diskInfo(path string) (total, used uint64) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0
	}
	var freeAvail, totalBytes, totalFree uint64
	r, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)))
	if r == 0 {
		return 0, 0
	}
	return totalBytes, totalBytes - totalFree
}
