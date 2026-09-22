//go:build !windows

package agent

import (
	"fmt"
	"os"
	"syscall"
)

func acquireAgentInstanceLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("该数据目录已有 Agent 运行或无法锁定: %w", err)
	}
	return f, nil
}
