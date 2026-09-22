package agent

import (
	"path/filepath"
	"testing"
)

func TestAgentInstanceLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".agent.lock")
	first, err := acquireAgentInstanceLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := acquireAgentInstanceLock(path); err == nil {
		second.Close()
		t.Fatal("two Agents can adopt the same data directory")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	third, err := acquireAgentInstanceLock(path)
	if err != nil {
		t.Fatal("exited Agent retained lock:", err)
	}
	third.Close()
}
