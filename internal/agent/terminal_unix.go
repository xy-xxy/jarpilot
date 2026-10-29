//go:build linux || darwin

package agent

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func terminalShellCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func terminateTerminalCommand(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func terminalDecodeOutput(output []byte) string { return strings.ToValidUTF8(string(output), "�") }
