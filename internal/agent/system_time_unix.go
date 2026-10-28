//go:build linux || darwin

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func currentSystemZone() string {
	if resolved, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		for _, prefix := range []string{"/usr/share/zoneinfo/", "/var/db/timezone/zoneinfo/"} {
			if strings.HasPrefix(resolved, prefix) {
				return strings.TrimPrefix(resolved, prefix)
			}
		}
	}
	if data, err := os.ReadFile("/etc/timezone"); err == nil {
		zone := strings.TrimSpace(string(data))
		if systemTimeZoneName.MatchString(zone) {
			return zone
		}
	}
	return time.Now().Location().String()
}

func platformSetClock(target time.Time) error {
	tv := unix.NsecToTimeval(target.UnixNano())
	return unix.Settimeofday(&tv)
}
