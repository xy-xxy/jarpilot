package agent

import (
	"bytes"
	"fmt"
	"os"
)

func inspectProcess(pid int) (ProcessDetails, error) {
	base := fmt.Sprintf("/proc/%d/", pid)
	executable, err := os.Readlink(base + "exe")
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("读取进程可执行文件失败: %w", err)
	}
	data, err := os.ReadFile(base + "cmdline")
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("读取进程参数失败: %w", err)
	}
	if len(data) == 0 || data[len(data)-1] != 0 {
		return ProcessDetails{}, fmt.Errorf("无法取得完整的进程参数")
	}
	parts := bytes.Split(data[:len(data)-1], []byte{0})
	args := make([]string, len(parts))
	for i := range parts {
		args[i] = string(parts[i])
	}
	cwd, err := os.Readlink(base + "cwd")
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("读取进程工作目录失败: %w", err)
	}
	return ProcessDetails{Executable: executable, Args: args, WorkingDir: cwd}, nil
}
