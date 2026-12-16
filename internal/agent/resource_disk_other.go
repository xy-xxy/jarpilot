//go:build !linux

package agent

import "os"

// preallocateBallast: without fallocate the file is filled with data.
func preallocateBallast(*os.File, int64, int64) error { return errPreallocateUnsupported }
