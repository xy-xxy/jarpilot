//go:build linux || darwin

package agent

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestTerminalSessionBuffersPipesByLine(t *testing.T) {
	for command, want := range map[string]bool{"ping x": false, "a || b": false, "a | b": true, "a || b | c": true, "a |& b": true} {
		if got := terminalHasPipe(command); got != want {
			t.Errorf("%s: %v", command, got)
		}
	}
	cmd := terminalSessionCommand(context.Background(), "tail -f x | grep y")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Error("command does not get its own process group")
	}
	if _, err := exec.LookPath("stdbuf"); err == nil && !strings.Contains(strings.Join(cmd.Args, " "), "-oL") {
		t.Errorf("stdbuf not used: %v", cmd.Args)
	}
	if args := terminalSessionCommand(context.Background(), "ping x").Args; len(args) != 3 || args[0] != "/bin/sh" {
		t.Errorf("plain command: %v", args)
	}
}
