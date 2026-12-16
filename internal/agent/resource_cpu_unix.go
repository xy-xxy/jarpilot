//go:build linux || darwin

package agent

import (
	"syscall"
	"time"
)

// selfCPUTime is the processor time this process has used, without the
// services it started.
func selfCPUTime() (time.Duration, bool) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0, false
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), true
}
