package agent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

func listJavaProcessCandidates() ([]JavaProcess, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("读取进程列表失败: %w", err)
	}
	result := make([]JavaProcess, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		exe, err := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if err != nil || managedProcessKind(exe, "") == "" && javaProcessName(exe) == "" {
			continue
		}
		item := JavaProcess{PID: pid, Name: exe}
		if raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline")); err == nil && len(raw) > 0 && raw[len(raw)-1] == 0 {
			parts := bytes.Split(raw[:len(raw)-1], []byte{0})
			args := make([]string, len(parts))
			for i := range parts {
				args[i] = string(parts[i])
			}
			item.Jar, _ = javaJarArgument(args)
			if isTomcatCommand(args) {
				item.Kind = "tomcat"
			}
		}
		if item.Kind == "" {
			item.Kind = managedProcessKind(exe, item.Jar)
		}
		if item.Kind == "" {
			continue
		}
		result = append(result, item)
	}
	return result, nil
}
