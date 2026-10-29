//go:build windows

package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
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

func terminalDecodeOutput(output []byte) string {
	if utf8.Valid(output) {
		return string(output)
	}
	if decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(output); err == nil {
		return string(decoded)
	}
	return strings.ToValidUTF8(string(output), "�")
}
