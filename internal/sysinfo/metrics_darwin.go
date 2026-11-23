//go:build darwin

package sysinfo

import (
	"os/exec"
	"strconv"
	"strings"
)

// macOS iostat does not expose matching read/write latency counters in its
// portable output. Leave disk I/O unavailable instead of labeling averages
// since boot as current activity.
func readDiskCounters(string) (diskCounters, bool) { return diskCounters{}, false }

func readNetworkCounters() (networkCounters, bool) {
	data, err := exec.Command("netstat", "-ibn").Output()
	if err != nil {
		return networkCounters{}, false
	}
	return parseDarwinNetstat(string(data))
}

func parseDarwinNetstat(data string) (networkCounters, bool) {
	var result networkCounters
	count := 0
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) < 10 || !strings.HasPrefix(f[2], "<Link#") || strings.HasPrefix(f[0], "lo") || strings.HasSuffix(f[0], "*") {
			continue
		}
		parse := func(index int) (uint64, bool) {
			value, err := strconv.ParseUint(f[index], 10, 64)
			return value, err == nil
		}
		rxBytes, a := parse(len(f) - 5)
		rxErrors, b := parse(len(f) - 6)
		txBytes, c := parse(len(f) - 2)
		txErrors, d := parse(len(f) - 3)
		if !a || !b || !c || !d {
			continue
		}
		result.receiveBytes += rxBytes
		result.sendBytes += txBytes
		result.receiveErrors += rxErrors
		result.sendErrors += txErrors
		count++
	}
	return result, count > 0
}

func readIOPressure() (float64, float64, bool) { return 0, 0, false }
