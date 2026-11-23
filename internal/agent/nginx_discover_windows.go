package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func listRunningNginxProcesses() ([]runningNginxProcess, error) {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	powershell := filepath.Join(systemDir, "WindowsPowerShell", "v1.0", "powershell.exe")
	script := "$ErrorActionPreference='Stop';Get-WmiObject Win32_Process -Filter \"Name='nginx.exe' OR Name='crest.exe'\" | ForEach-Object { [string]$_.ProcessId + '|' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$_.ExecutablePath)) + '|' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$_.CommandLine)) }"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return nil, fmt.Errorf("读取运行中的 nginx/Crest 失败: %w", err)
	}
	out := make([]runningNginxProcess, 0)
	scan := bufio.NewScanner(bytes.NewReader(raw))
	for scan.Scan() {
		parts := strings.SplitN(strings.TrimSpace(scan.Text()), "|", 3)
		if len(parts) != 3 {
			continue
		}
		pid, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		exe, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			continue
		}
		cmd, err := base64.StdEncoding.DecodeString(parts[2])
		if err != nil {
			continue
		}
		args, err := windows.DecomposeCommandLine(string(cmd))
		if err != nil {
			continue
		}
		out = append(out, runningNginxProcess{PID: pid, Executable: string(exe), Args: args})
	}
	return out, scan.Err()
}
