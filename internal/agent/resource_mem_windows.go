//go:build windows

package agent

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// The memory comes straight from the system: the Go heap would have the
// garbage collector keep as much again in reserve and return it late.
func allocResourceMemory(size int) ([]byte, error) {
	address, err := windows.VirtualAlloc(0, uintptr(size), windows.MEM_RESERVE|windows.MEM_COMMIT, windows.PAGE_READWRITE)
	if err != nil {
		return nil, err
	}
	// Not memory of the Go heap, so the collector never moves or frees it.
	return unsafe.Slice(*(**byte)(unsafe.Pointer(&address)), size), nil
}

func freeResourceMemory(block []byte) error {
	// Size 0 with MEM_RELEASE returns the whole region.
	return windows.VirtualFree(uintptr(unsafe.Pointer(&block[0])), 0, windows.MEM_RELEASE)
}
