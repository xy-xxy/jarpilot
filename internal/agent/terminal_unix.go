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

// terminalSessionCommand prepares a command whose output is read while it runs.
// Behind a pipe the C library collects whole blocks, which would hold back
// "tail -f x | grep y"; stdbuf makes those programs write line by line. It works
// through LD_PRELOAD, so it is only used where there is a pipe.
func terminalSessionCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := terminalShellCommand(ctx, command)
	if terminalHasPipe(command) {
		if stdbuf, err := exec.LookPath("stdbuf"); err == nil {
			buffered := exec.CommandContext(ctx, stdbuf, "-oL", "-eL", "/bin/sh", "-c", command)
			buffered.SysProcAttr = cmd.SysProcAttr
			cmd = buffered
		}
	}
	cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1")
	return cmd
}

func terminalHasPipe(command string) bool {
	return strings.Contains(strings.ReplaceAll(command, "||", ""), "|")
}

func interruptTerminalCommand(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
}

// Output that is not UTF-8 is not guessed at.
const terminalMayBeGBK = false

func terminalDecodeOutput(output []byte) string { return strings.ToValidUTF8(string(output), "�") }
