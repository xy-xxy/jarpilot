package agent

import (
	"runtime"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestTerminalExecRunsOneCommandAndBoundsOutput(t *testing.T) {
	c := &Connector{paths: NewPaths(t.TempDir())}
	result, err := c.runTerminalCommand(proto.TerminalExecPayload{Command: "echo jarpilot-terminal", TimeoutSeconds: 10})
	if err != nil || result.ExitCode != 0 || !strings.Contains(result.Output, "jarpilot-terminal") || result.TimedOut {
		t.Fatalf("command result: %+v, %v", result, err)
	}
	var out boundedTerminalOutput
	_, _ = out.Write([]byte(strings.Repeat("x", terminalOutputLimit+100)))
	if !out.truncated || out.buf.Len() != terminalOutputLimit {
		t.Fatalf("output limit: %d, truncated=%v", out.buf.Len(), out.truncated)
	}
	if _, err := c.runTerminalCommand(proto.TerminalExecPayload{Command: "  "}); err == nil {
		t.Fatal("empty command accepted")
	}
	if _, err := c.runTerminalCommand(proto.TerminalExecPayload{Command: "echo x", TimeoutSeconds: 121}); err == nil {
		t.Fatal("oversized timeout accepted")
	}
}

func TestTerminalExecReportsExitAndTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell fixture")
	}
	c := &Connector{paths: NewPaths(t.TempDir())}
	result, err := c.runTerminalCommand(proto.TerminalExecPayload{Command: "printf failed; exit 7", TimeoutSeconds: 10})
	if err != nil || result.ExitCode != 7 || result.Output != "failed" {
		t.Fatalf("nonzero exit: %+v, %v", result, err)
	}
	result, err = c.runTerminalCommand(proto.TerminalExecPayload{Command: "sleep 3", TimeoutSeconds: 1})
	if err != nil || !result.TimedOut || result.ExitCode != -1 {
		t.Fatalf("timeout: %+v, %v", result, err)
	}
}
