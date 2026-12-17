//go:build !windows

package agent

import (
	"os/exec"
	"syscall"
)

// 单独进程组，便于连同子进程一起收拾
func applySysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// applyDetachedSysProcAttr starts a program that outlives the Agent in a
// session of its own, so nothing sent to the Agent's session or process group
// reaches it. Managed services keep applySysProcAttr: the supervisor stops
// them by process group.
func applyDetachedSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func hideWindow(*exec.Cmd) {}

func gracefulStop(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
