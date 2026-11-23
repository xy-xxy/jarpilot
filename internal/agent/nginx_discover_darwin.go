package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func listRunningNginxProcesses() ([]runningNginxProcess, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,comm=").Output()
	if err != nil {
		return nil, fmt.Errorf("读取运行进程失败: %w", err)
	}
	out := make([]runningNginxProcess, 0)
	scan := bufio.NewScanner(bytes.NewReader(raw))
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) < 2 || !proxyExecutableName(filepath.Base(fields[1])) {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		data, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			continue
		}
		exe, args, err := parseDarwinProcessArgs(data)
		if err != nil {
			continue
		}
		out = append(out, runningNginxProcess{PID: pid, Executable: exe, Args: args})
	}
	return out, scan.Err()
}
