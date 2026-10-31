//go:build linux

package agent

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func procCPUTime(pid int) (time.Duration, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	return parseLinuxProcessCPU(string(data))
}

func parseLinuxProcessCPU(data string) (time.Duration, bool) {
	end := strings.LastIndex(data, ")")
	if end < 0 {
		return 0, false
	}
	f := strings.Fields(data[end+1:])
	if len(f) < 13 {
		return 0, false
	}
	user, err1 := strconv.ParseUint(f[11], 10, 64)
	kernel, err2 := strconv.ParseUint(f[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	// Linux /proc stat CPU ticks use USER_HZ=100 on supported architectures.
	return time.Duration(user+kernel) * time.Second / 100, true
}
