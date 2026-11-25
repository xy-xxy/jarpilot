package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"jarpilot/internal/proto"
)

const terminalOutputLimit = 256 << 10

type boundedTerminalOutput struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	truncated bool
}

func (o *boundedTerminalOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	available := terminalOutputLimit - o.buf.Len()
	if available > len(p) {
		available = len(p)
	}
	if available > 0 {
		_, _ = o.buf.Write(p[:available])
	}
	if available < len(p) {
		o.truncated = true
	}
	return len(p), nil
}

// decodeConsoleText decodes what Windows programs write: UTF-8 or the Chinese
// code page.
func decodeConsoleText(output []byte) string {
	if utf8.Valid(output) {
		return string(output)
	}
	if decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(output); err == nil {
		return string(decoded)
	}
	return strings.ToValidUTF8(string(output), "�")
}

func (c *Connector) runTerminalCommand(input proto.TerminalExecPayload) (proto.TerminalExecResult, error) {
	p, err := proto.NormalizeTerminalExec(input)
	if err != nil {
		return proto.TerminalExecResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(p.TimeoutSeconds)*time.Second)
	defer cancel()
	cmd := terminalShellCommand(ctx, p.Command)
	cmd.Dir = c.paths.Base
	cmd.Cancel = func() error { return terminateTerminalCommand(cmd) }
	cmd.WaitDelay = 3 * time.Second
	output := &boundedTerminalOutput{}
	cmd.Stdout, cmd.Stderr = output, output
	start := time.Now()
	err = cmd.Run()
	result := proto.TerminalExecResult{Output: terminalDecodeOutput(output.buf.Bytes()), Truncated: output.truncated, DurationMS: time.Since(start).Milliseconds()}
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		result.TimedOut = true
		result.ExitCode = -1
		return result, nil
	}
	if err == nil {
		return result, nil
	}
	// Including a command that left a background process holding the output.
	var exit *exec.ExitError
	if errors.As(err, &exit) || errors.Is(err, exec.ErrWaitDelay) {
		result.ExitCode = terminalExitCode(cmd, err)
		return result, nil
	}
	return proto.TerminalExecResult{}, fmt.Errorf("启动终端命令失败: %w", err)
}
