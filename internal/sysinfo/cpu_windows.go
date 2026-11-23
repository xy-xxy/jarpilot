//go:build windows

package sysinfo

import (
	"encoding/binary"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var ntQuerySystemInformation = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQuerySystemInformation")

// SystemProcessorPerformanceInformation is available on Windows 7. Each
// record starts with IdleTime, KernelTime and UserTime (100 ns units).
func readWindowsCoreCPUStats() []cpuTicks {
	count := runtime.NumCPU()
	if count <= 0 || count > 256 {
		return nil
	}
	buf := make([]byte, count*48)
	var returned uint32
	status, _, _ := ntQuerySystemInformation.Call(8, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&returned)))
	if status != 0 || returned < 44 {
		return nil
	}
	stride := int(returned) / count
	if stride != 44 && stride != 48 {
		return nil
	}
	n := count
	if n*stride > int(returned) {
		return nil
	}
	cores := make([]cpuTicks, n)
	for i := 0; i < n; i++ {
		off := i * stride
		idle := binary.LittleEndian.Uint64(buf[off : off+8])
		kernel := binary.LittleEndian.Uint64(buf[off+8 : off+16])
		user := binary.LittleEndian.Uint64(buf[off+16 : off+24])
		cores[i] = cpuTicks{idle: idle, total: kernel + user}
	}
	return cores
}

func perCoreCPUPercent() []float64 {
	first := readWindowsCoreCPUStats()
	if len(first) == 0 {
		return nil
	}
	time.Sleep(500 * time.Millisecond)
	second := readWindowsCoreCPUStats()
	if len(first) != len(second) {
		return nil
	}
	usage := make([]float64, len(first))
	for i := range first {
		if second[i].total <= first[i].total || second[i].idle < first[i].idle {
			return nil
		}
		total := float64(second[i].total - first[i].total)
		usage[i] = 100 * (1 - float64(second[i].idle-first[i].idle)/total)
		if usage[i] < 0 {
			usage[i] = 0
		}
		if usage[i] > 100 {
			usage[i] = 100
		}
	}
	return usage
}
