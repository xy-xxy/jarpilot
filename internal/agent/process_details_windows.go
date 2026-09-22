package agent

import (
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

func inspectProcess(pid int) (ProcessDetails, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("读取进程可执行文件失败: %w", err)
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &n); err != nil {
		return ProcessDetails{}, fmt.Errorf("读取进程可执行文件失败: %w", err)
	}
	executable := windows.UTF16ToString(buf[:n])
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return ProcessDetails{}, err
	}
	powershell := filepath.Join(systemDir, "WindowsPowerShell", "v1.0", "powershell.exe")
	// PowerShell 2 / Windows 7 compatible: WMI and base64 ASCII lines, no ConvertTo-Json.
	// The only interpolated input is a validated numeric PID; never run via cmd.exe.
	script := "$ErrorActionPreference='Stop';$p=Get-WmiObject -Class Win32_Process -Filter 'ProcessId=" + strconv.Itoa(pid) + "';" +
		"if($null -eq $p -or [string]::IsNullOrEmpty($p.CommandLine) -or [string]::IsNullOrEmpty($p.ExecutablePath)){exit 2};" +
		"[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$p.ExecutablePath));" +
		"[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$p.CommandLine))"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("无法读取进程完整命令行，拒绝接管: %w", err)
	}
	lines := strings.Fields(string(out))
	if len(lines) != 2 {
		return ProcessDetails{}, fmt.Errorf("进程命令行查询返回无效数据")
	}
	image, err := base64.StdEncoding.DecodeString(lines[0])
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("进程路径编码无效: %w", err)
	}
	command, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("进程命令行编码无效: %w", err)
	}
	if !strings.EqualFold(filepath.Clean(string(image)), filepath.Clean(executable)) {
		return ProcessDetails{}, fmt.Errorf("进程可执行文件查询结果不一致")
	}
	args, err := windows.DecomposeCommandLine(string(command)) // Calls CommandLineToArgvW and frees its result.
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("解析进程命令行失败: %w", err)
	}
	return ProcessDetails{Executable: executable, Args: args}, nil
}
