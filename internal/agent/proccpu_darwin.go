//go:build darwin

package agent

import (
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func procCPUTime(pid int) (time.Duration, bool) {
	data, err := exec.Command("ps", "-o", "cputime=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, false
	}
	return parseDarwinCPUTime(strings.TrimSpace(string(data)))
}

func parseDarwinCPUTime(raw string) (time.Duration, bool) {
	parts := strings.Split(raw, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	last, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil || last < 0 {
		return 0, false
	}
	minutes, err := strconv.ParseUint(parts[len(parts)-2], 10, 64)
	if err != nil {
		return 0, false
	}
	seconds := float64(minutes*60) + last
	if len(parts) == 3 {
		hoursPart := parts[0]
		days := uint64(0)
		if strings.Contains(hoursPart, "-") {
			fields := strings.SplitN(hoursPart, "-", 2)
			days, err = strconv.ParseUint(fields[0], 10, 64)
			if err != nil {
				return 0, false
			}
			hoursPart = fields[1]
		}
		hours, err := strconv.ParseUint(hoursPart, 10, 64)
		if err != nil {
			return 0, false
		}
		seconds += float64(days*86400 + hours*3600)
	}
	return time.Duration(seconds * float64(time.Second)), true
}
