//go:build windows

package agent

import (
	"time"

	"golang.org/x/sys/windows"
)

// selfCPUTime is the processor time this process has used, without the
// services it started.
func selfCPUTime() (time.Duration, bool) {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	value := func(f windows.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration(value(kernel)+value(user)) * 100, true
}
