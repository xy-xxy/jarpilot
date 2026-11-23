//go:build darwin

package sysinfo

import (
	"encoding/binary"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func memInfo() (total, used uint64) {
	total, _ = unix.SysctlUint64("hw.memsize")
	// vm_stat 输出 page 数
	out, err := exec.Command("vm_stat").Output()
	if err != nil {
		return total, 0
	}
	pageSize := uint64(4096)
	var active, wired, compressed uint64
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "page size of") {
			f := strings.Fields(line)
			for _, w := range f {
				if v, err := strconv.ParseUint(w, 10, 64); err == nil {
					pageSize = v
				}
			}
		}
		parse := func(prefix string) (uint64, bool) {
			if !strings.HasPrefix(line, prefix) {
				return 0, false
			}
			s := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(line, prefix)), ".")
			v, err := strconv.ParseUint(s, 10, 64)
			return v, err == nil
		}
		if v, ok := parse("Pages active:"); ok {
			active = v
		}
		if v, ok := parse("Pages wired down:"); ok {
			wired = v
		}
		if v, ok := parse("Pages occupied by compressor:"); ok {
			compressed = v
		}
	}
	used = (active + wired + compressed) * pageSize
	return
}

func cpuPercent() float64 { return -1 }

func uptimeSec() int64 {
	raw, err := unix.SysctlRaw("kern.boottime")
	if err != nil || len(raw) < 8 {
		return -1
	}
	boot := int64(binary.LittleEndian.Uint64(raw[:8]))
	if boot <= 0 {
		return -1
	}
	return time.Now().Unix() - boot
}

func diskInfo(path string) (total, used uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	total = st.Blocks * uint64(st.Bsize)
	free := st.Bavail * uint64(st.Bsize)
	if total >= free {
		used = total - free
	}
	return
}
