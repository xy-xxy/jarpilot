//go:build linux || darwin

package agent

import "syscall"

// The memory comes straight from the system: the Go heap would have the
// garbage collector keep as much again in reserve and return it late.
func allocResourceMemory(size int) ([]byte, error) {
	return syscall.Mmap(-1, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
}

func freeResourceMemory(block []byte) error { return syscall.Munmap(block) }
