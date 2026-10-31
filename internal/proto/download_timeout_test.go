package proto

import (
	"testing"
	"time"
)

func TestAgentUpgradeTimeoutScalesForSlowLinks(t *testing.T) {
	if got := AgentUpgradeTimeout(0); got != 10*time.Minute {
		t.Fatalf("empty: %v", got)
	}
	if got := AgentUpgradeTimeout(25 << 20); got < 50*time.Minute || got > 70*time.Minute {
		t.Fatalf("25 MiB: %v", got)
	}
	if got := AgentUpgradeTimeout(MaxFileSize); got != 2*time.Hour {
		t.Fatalf("cap: %v", got)
	}
}
