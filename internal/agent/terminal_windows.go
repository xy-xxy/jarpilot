//go:build windows

package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

func terminalShellCommand(ctx context.Context, command string) *exec.Cmd {
	shell := "cmd.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		shell = filepath.Join(root, "System32", "cmd.exe")
	}
	return exec.CommandContext(ctx, shell, "/D", "/C", command)
}

func terminateTerminalCommand(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tool := "taskkill.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		tool = filepath.Join(root, "System32", "taskkill.exe")
	}
	if err := exec.CommandContext(ctx, tool, "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}

func terminalSessionCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := terminalShellCommand(ctx, command)
	cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1")
	return cmd
}

// A service has no console to send Ctrl+C through; the caller kills the tree.
func interruptTerminalCommand(*exec.Cmd) error { return errors.New("not supported") }

const terminalMayBeGBK = true

func terminalDecodeOutput(output []byte) string {
	return decodeConsoleText(output)
}
