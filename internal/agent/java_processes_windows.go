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

func listJavaProcessCandidates() ([]JavaProcess, error) {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	powershell := filepath.Join(systemDir, "WindowsPowerShell", "v1.0", "powershell.exe")
	// WMI and PowerShell 2 are available on Windows 7. Output contains only
	// Command lines are encoded to preserve quoting and separators. Only the
	// -jar path is returned to the browser; full arguments require inspection.
	script := "$ErrorActionPreference='Stop';Get-WmiObject Win32_Process -Filter \"Name='java.exe' OR Name='javaw.exe' OR Name='redis-server.exe' OR Name='minio.exe' OR Name='rustfs.exe'\" | ForEach-Object { [string]$_.ProcessId + '|' + [string]$_.Name + '|' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$_.CommandLine)) }"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return nil, fmt.Errorf("读取 Java 进程列表失败: %w", err)
	}
	result := make([]JavaProcess, 0)
	scan := bufio.NewScanner(bytes.NewReader(out))
	for scan.Scan() {
		parts := strings.SplitN(strings.TrimSpace(scan.Text()), "|", 3)
		if len(parts) != 3 {
			continue
		}
		pid, err := strconv.Atoi(parts[0])
		if err == nil {
			item := JavaProcess{PID: pid, Name: parts[1]}
			if raw, err := base64.StdEncoding.DecodeString(parts[2]); err == nil {
				if args, err := windows.DecomposeCommandLine(string(raw)); err == nil {
					item.Jar, _ = javaJarArgument(args)
					if isTomcatCommand(args) {
						item.Kind = "tomcat"
					}
				}
			}
			result = append(result, item)
		}
	}
	return result, scan.Err()
}
