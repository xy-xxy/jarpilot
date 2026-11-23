//go:build windows

package securefile

import (
	"os"
	"syscall"
	"unsafe"
)

var procReplaceFileW = syscall.NewLazyDLL("kernel32.dll").NewProc("ReplaceFileW")

const replaceFileIgnoreMergeErrors = 0x2

// replaceFile uses ReplaceFileW (Windows XP+, so Windows 7 too) when the
// target exists: unlike a rename it keeps the original file's ACL, owner and
// attributes, so hardening applied to a configuration file survives saves.
func replaceFile(tmp, path string) error {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return os.Rename(tmp, path)
	}
	target, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	replacement, err := syscall.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	ok, _, callErr := procReplaceFileW.Call(uintptr(unsafe.Pointer(target)), uintptr(unsafe.Pointer(replacement)), 0, replaceFileIgnoreMergeErrors, 0, 0)
	if ok == 0 {
		return &os.LinkError{Op: "replace", Old: tmp, New: path, Err: callErr}
	}
	return nil
}
