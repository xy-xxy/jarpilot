//go:build darwin

package agent

import (
	"os/exec"
	"strconv"
	"strings"
)

// procRSS 返回进程常驻内存（字节），失败返回 0
func procRSS(pid int) uint64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	kb, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0
	}
	return kb * 1024
}
