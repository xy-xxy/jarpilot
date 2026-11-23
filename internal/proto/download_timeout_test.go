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
	if got := AgentUpgradeTimeout(MaxFileSize); got != 12*time.Hour {
		t.Fatalf("cap: %v", got)
	}
}

func TestFileTransferTimeoutAllowsWeakLinks(t *testing.T) {
	if got := FileTransferTimeout(0); got != 30*time.Minute {
		t.Fatalf("minimum: %v", got)
	}
	if got := FileTransferTimeout(180 << 20); got < 6*time.Hour {
		t.Fatalf("180 MiB: %v", got)
	}
	if got := FileTransferTimeout(MaxFileSize); got != 12*time.Hour {
		t.Fatalf("maximum: %v", got)
	}
}
