//go:build linux

package agent

import (
	"testing"
	"time"
)

func TestParseLinuxProcessCPUWithParenthesesInName(t *testing.T) {
	value, ok := parseLinuxProcessCPU("123 (a worker) [java]) S 1 1 1 1 1 1 1 1 1 1 250 150 0 0")
	if !ok || value != 4*time.Second {
		t.Fatalf("cpu: %v %v", value, ok)
	}
}
