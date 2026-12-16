//go:build linux

package agent

import (
	"errors"
	"os"
	"syscall"
)

// preallocateBallast has the filesystem hand out the blocks without writing
// them, which takes no time and does not wear the disk.
func preallocateBallast(f *os.File, offset, length int64) error {
	for {
		err := syscall.Fallocate(int(f.Fd()), 0, offset, length)
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.EINVAL):
			return errPreallocateUnsupported
		}
		return err
	}
}
