//go:build darwin

package sysinfo

import (
	"runtime"

	"golang.org/x/sys/unix"
)

func systemIdentity() (name, version, kernel string, bits int) {
	name = "macOS"
	version, _ = unix.Sysctl("kern.osproductversion")
	var info unix.Utsname
	if unix.Uname(&info) == nil {
		kernel = unix.ByteSliceToString(info.Release[:])
	}
	bits = 64
	if runtime.GOARCH == "386" {
		bits = 32
	}
	return
}
