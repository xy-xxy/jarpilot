//go:build windows

package agent

import (
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

func applySysProcAttr(cmd *exec.Cmd) {
	// Do not tie a business process to the Agent's console. Its inherited log
	// handles stay usable while the Agent exits for a preserving upgrade.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

// applyDetachedSysProcAttr starts a program that outlives the Agent, without
// its console.
func applyDetachedSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

// Windows 控制台 java 进程没有通用的优雅关闭信号，直接结束进程树
func gracefulStop(cmd *exec.Cmd) {
	_ = killTree(cmd)
}

func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
}
