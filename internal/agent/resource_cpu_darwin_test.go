//go:build darwin

package agent

import "testing"

func TestParseTopIdle(t *testing.T) {
	const out = "CPU usage: 9.8% user, 5.10% sys, 85.10% idle\nCPU usage: 20.0% user, 12.5% sys, 67.50% idle \n"
	if got, ok := parseTopIdle(out); !ok || got != 32.5 {
		t.Fatalf("busy = %v %v, want 32.5", got, ok)
	}
	if _, ok := parseTopIdle("CPU usage: 9.8% user, 5.10% sys, 85.10% idle\n"); ok {
		t.Fatal("took the usage since boot for the current one")
	}
}
