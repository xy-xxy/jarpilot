package agent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

func listRunningNginxProcesses() ([]runningNginxProcess, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("读取运行进程失败: %w", err)
	}
	out := make([]runningNginxProcess, 0)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		base := filepath.Join("/proc", entry.Name())
		exe, err := os.Readlink(filepath.Join(base, "exe"))
		if err != nil || !proxyExecutableName(filepath.Base(exe)) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(base, "cmdline"))
		if err != nil || len(raw) == 0 || raw[len(raw)-1] != 0 {
			continue
		}
		parts := bytes.Split(raw[:len(raw)-1], []byte{0})
		args := make([]string, len(parts))
		for i, part := range parts {
			args[i] = string(part)
		}
		cwd, _ := os.Readlink(filepath.Join(base, "cwd"))
		out = append(out, runningNginxProcess{PID: pid, Executable: exe, Args: args, WorkDir: cwd})
	}
	return out, nil
}
