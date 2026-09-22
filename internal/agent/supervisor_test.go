//go:build !windows

package agent

import (
	"path/filepath"
	"syscall"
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

func TestSupervisorLifecycleAndCrashRestart(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	spec := &ServiceSpec{
		Name: "t1", JarPath: filepath.Join(paths.Base, "x.jar"),
		Exec:    []string{"/bin/sh", "-c", "sleep 60"},
		Restart: RestartPolicy{Enabled: true, BackoffSeconds: 1, MaxRetries: 5},
	}
	s := NewSupervisor(spec, &AgentConfig{}, paths)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, s, StateRunning, 3*time.Second)
	if st.PID <= 0 {
		t.Fatal("running 状态应有 PID")
	}

	// 崩溃自动拉起
	_ = syscall.Kill(st.PID, syscall.SIGKILL)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		cur := s.Status()
		if cur.State == StateRunning && cur.PID != st.PID {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cur := s.Status()
	if cur.State != StateRunning || cur.PID == st.PID || cur.Restarts < 1 {
		t.Fatalf("崩溃后未自动拉起: %+v", cur)
	}

	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if got := s.Status().State; got != StateStopped {
		t.Fatalf("停止后状态 = %s", got)
	}
}

func TestSupervisorNoRestartWhenDisabled(t *testing.T) {
	paths := NewPaths(t.TempDir())
	_ = paths.EnsureDirs()
	spec := &ServiceSpec{
		Name: "t2", JarPath: filepath.Join(paths.Base, "x.jar"),
		Exec:    []string{"/bin/sh", "-c", "exit 3"},
		Restart: RestartPolicy{Enabled: false},
	}
	s := NewSupervisor(spec, &AgentConfig{}, paths)
	_ = s.Start()
	st := waitState(t, s, StateFailed, 3*time.Second)
	if st.Restarts != 0 {
		t.Errorf("关闭自动重启却发生了重启: %+v", st)
	}
}
