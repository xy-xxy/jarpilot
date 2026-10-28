package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func listJavaProcessCandidates() ([]JavaProcess, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,comm=").Output()
	if err != nil {
		return nil, fmt.Errorf("读取进程列表失败: %w", err)
	}
	result := make([]JavaProcess, 0)
	scan := bufio.NewScanner(bytes.NewReader(out))
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		space := strings.IndexAny(line, " \t")
		if space < 1 {
			continue
		}
		pid, err := strconv.Atoi(line[:space])
		if err == nil {
			item := JavaProcess{PID: pid, Name: strings.TrimSpace(line[space+1:])}
			if javaProcessName(item.Name) != "" {
				if raw, err := unix.SysctlRaw("kern.procargs2", pid); err == nil {
					if _, args, err := parseDarwinProcessArgs(raw); err == nil {
						item.Jar, _ = javaJarArgument(args)
					}
				}
			}
			result = append(result, item)
		}
	}
	return result, scan.Err()
}
