package agent

import (
	"testing"
	"time"
)

func waitState(t *testing.T, s *Supervisor, want State, timeout time.Duration) Status {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := s.Status()
		if st.State == want {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("等待状态 %s 超时，当前 %s", want, s.Status().State)
	return Status{}
}

func newHandoffManager(t *testing.T) *Manager {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	return NewManager(&AgentConfig{}, paths)
}
