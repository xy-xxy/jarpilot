//go:build windows

package sysinfo

import (
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
)

func windowsReleaseName(major, minor, build uint32, productType byte) string {
	if productType != 1 {
		switch {
		case build >= 26100:
			return "Windows Server 2025"
		case build >= 20348:
			return "Windows Server 2022"
		case build >= 17763:
			return "Windows Server 2019"
		case build >= 14393:
			return "Windows Server 2016"
		default:
			return "Windows Server"
		}
	}
	switch {
	case major == 10 && build >= 22000:
		return "Windows 11"
	case major == 10:
		return "Windows 10"
	case major == 6 && minor == 3:
		return "Windows 8.1"
	case major == 6 && minor == 2:
		return "Windows 8"
	case major == 6 && minor == 1:
		return "Windows 7"
	default:
		return "Windows"
	}
}

func systemIdentity() (name, version, kernel string, bits int) {
	info := windows.RtlGetVersion()
	name = windowsReleaseName(info.MajorVersion, info.MinorVersion, info.BuildNumber, info.ProductType)
	version = fmt.Sprintf("%d.%d.%d", info.MajorVersion, info.MinorVersion, info.BuildNumber)
	bits = 64
	if runtime.GOARCH == "386" {
		bits = 32
		var wow64 bool
		if windows.IsWow64Process(windows.CurrentProcess(), &wow64) == nil && wow64 {
			bits = 64
		}
	}
	return
}
