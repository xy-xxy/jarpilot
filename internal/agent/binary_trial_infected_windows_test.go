//go:build windows

package agent

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// A program antivirus will not let start is reported as blocked, not as a
// program that cannot run on this machine.
func TestTrialRunExplainsProgramBlockedByAntivirus(t *testing.T) {
	err := &os.PathError{Op: "fork/exec", Path: `C:\x\redis-server.exe`, Err: windows.ERROR_VIRUS_INFECTED}
	reason, conclusive := trialFailure("", err)
	if !conclusive || !strings.Contains(reason, "判定为病毒或潜在不需要的软件") || !strings.Contains(reason, "保护历史记录") {
		t.Fatalf("reason %q conclusive %v", reason, conclusive)
	}
}
