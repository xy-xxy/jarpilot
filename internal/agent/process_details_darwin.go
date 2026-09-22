package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

func inspectProcess(pid int) (ProcessDetails, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("读取进程原始参数失败: %w", err)
	}
	executable, args, err := parseDarwinProcessArgs(raw)
	if err != nil {
		return ProcessDetails{}, err
	}
	// lsof's NUL-delimited field format preserves spaces and newlines in cwd names.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-F0n").Output()
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("读取进程工作目录失败: %w", err)
	}
	var cwd string
	for _, field := range bytes.Split(out, []byte{0}) {
		field = bytes.TrimLeft(field, "\n")
		if len(field) > 1 && field[0] == 'n' {
			if cwd != "" {
				return ProcessDetails{}, fmt.Errorf("进程工作目录信息不唯一")
			}
			cwd = string(field[1:])
		}
	}
	if !filepath.IsAbs(cwd) {
		return ProcessDetails{}, fmt.Errorf("无法取得进程工作目录")
	}
	if !filepath.IsAbs(executable) {
		return ProcessDetails{}, fmt.Errorf("无法确认真实可执行文件的绝对路径")
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return ProcessDetails{}, fmt.Errorf("无法确认真实可执行文件: %w", err)
	}
	return ProcessDetails{Executable: executable, Args: args, WorkingDir: cwd}, nil
}

func parseDarwinProcessArgs(raw []byte) (string, []string, error) {
	if len(raw) < 5 {
		return "", nil, fmt.Errorf("进程参数数据不完整")
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4])) // Darwin amd64 and arm64 are little endian.
	if argc < 1 || argc > len(raw)-4 {
		return "", nil, fmt.Errorf("进程参数数量无效")
	}
	data := raw[4:]
	end := bytes.IndexByte(data, 0)
	if end <= 0 {
		return "", nil, fmt.Errorf("进程可执行文件路径缺失")
	}
	executable := string(data[:end])
	data = data[end+1:]
	for len(data) > 0 && data[0] == 0 {
		data = data[1:]
	}
	args := make([]string, 0, argc)
	for i := 0; i < argc; i++ {
		end := bytes.IndexByte(data, 0)
		if end < 0 {
			return "", nil, fmt.Errorf("进程参数被截断")
		}
		args = append(args, string(data[:end]))
		data = data[end+1:]
	}
	return executable, args, nil
}
