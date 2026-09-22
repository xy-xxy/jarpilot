package agent

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func processIdentity(pid int) (string, error) {
	if pid <= 0 {
		return "", os.ErrNotExist
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	start, err := linuxProcessStart(stat)
	if err != nil {
		return "", err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("读取系统启动标识失败: %w", err)
	}
	bootID := strings.TrimSpace(string(boot))
	if bootID == "" {
		return "", fmt.Errorf("系统启动标识为空")
	}
	return fmt.Sprintf("linux:%s:%d:%s", bootID, pid, start), nil
}

func linuxProcessStart(stat []byte) (string, error) {
	// comm (field 2) may contain spaces and parentheses; field 22 is relative to its final ')'.
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return "", fmt.Errorf("无效的 /proc/stat 进程信息")
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 20 {
		return "", fmt.Errorf("/proc/stat 缺少进程创建时间")
	}
	if fields[0] == "Z" || fields[0] == "X" || fields[0] == "x" {
		return "", os.ErrNotExist
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return "", fmt.Errorf("无效的进程创建时间: %w", err)
	}
	return strconv.FormatUint(start, 10), nil
}
