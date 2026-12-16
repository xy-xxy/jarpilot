//go:build darwin

package agent

import (
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

var topIdle = regexp.MustCompile(`CPU usage:.* ([0-9.]+)% idle`)

// machineCPUPercent measures for a second with top: macOS only offers its
// counters through cgo. The first sample covers the time since boot.
func machineCPUPercent() (float64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/top", "-l", "2", "-n", "0", "-s", "1").Output()
	if err != nil {
		return 0, false
	}
	return parseTopIdle(string(out))
}

func parseTopIdle(out string) (float64, bool) {
	found := topIdle.FindAllStringSubmatch(out, -1)
	if len(found) < 2 {
		return 0, false
	}
	idle, err := strconv.ParseFloat(found[len(found)-1][1], 64)
	return clampFloat(100-idle, 0, 100), err == nil
}
