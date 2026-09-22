//go:build !windows

package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func newHandoffManager(t *testing.T) *Manager {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	return NewManager(&AgentConfig{}, paths)
}

func addHandoffService(t *testing.T, m *Manager, name string, auto bool) *Supervisor {
	t.Helper()
	spec := &ServiceSpec{Name: name, Exec: []string{"/bin/sleep", "60"}, AutoStart: auto, Restart: RestartPolicy{Enabled: true, BackoffSeconds: 1}}
	if err := m.Add(spec); err != nil {
		t.Fatal(err)
	}
	s, err := m.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func recoveredHandoffManager(t *testing.T, old *Manager) *Manager {
	t.Helper()
	m := NewManager(old.cfg, old.paths)
	if err := m.LoadAll(); err != nil {
		t.Fatal(err)
	}
	if err := m.RecoverProcesses(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.StopAll)
	return m
}

func waitNewHandoffPID(t *testing.T, s *Supervisor, old int) Status {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		st := s.Status()
		if st.State == StateRunning && st.PID > 0 && st.PID != old {
			return st
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("process did not restart: %+v", s.Status())
	return Status{}
}

func TestManagerHandoffPreservesPIDsAndManualStops(t *testing.T) {
	old := newHandoffManager(t)
	manual := addHandoffService(t, old, "manual-running", false)
	auto := addHandoffService(t, old, "auto-running", true)
	stopped := addHandoffService(t, old, "manual-stopped", true)
	for _, s := range []*Supervisor{manual, auto} {
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if old.UpgradeInProgress() {
			_ = old.AbortUpgrade()
		}
		old.StopAll()
	})
	manualPID := waitState(t, manual, StateRunning, 3*time.Second).PID
	autoPID := waitState(t, auto, StateRunning, 3*time.Second).PID
	if err := old.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	if !old.UpgradeInProgress() {
		t.Fatal("upgrade flag not set")
	}
	for _, s := range []*Supervisor{manual, auto, stopped} {
		if s.Start() == nil || s.Stop() == nil || s.Restart() == nil {
			t.Fatal("handoff accepted lifecycle mutation")
		}
	}
	if _, err := os.Stat(handoffManifestPath(old.paths)); err != nil {
		t.Fatal(err)
	}
	next := recoveredHandoffManager(t, old)
	// The retired manager stays detached; the new one is now the sole supervisor.
	t.Cleanup(func() { old.mu.Lock(); old.upgrading = false; old.mu.Unlock() })
	next.StartAutoStart()
	newManual, _ := next.Get("manual-running")
	newAuto, _ := next.Get("auto-running")
	newStopped, _ := next.Get("manual-stopped")
	if st := newManual.Status(); st.PID != manualPID || st.AutoStart {
		t.Fatalf("manual-running changed: %+v", st)
	}
	if st := newAuto.Status(); st.PID != autoPID {
		t.Fatalf("auto-running PID changed: %+v", st)
	}
	if st := newStopped.Status(); st.State != StateStopped || st.PID != 0 {
		t.Fatalf("manually stopped service auto-started: %+v", st)
	}
	if err := newManual.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(processRecordPath(old.paths, "manual-running")); !os.IsNotExist(err) {
		t.Fatal("stop did not remove process record")
	}
	if err := newManual.Start(); err != nil {
		t.Fatal(err)
	}
	if waitNewHandoffPID(t, newManual, manualPID).PID == manualPID {
		t.Fatal("explicit start did not launch new process")
	}
	if err := syscall.Kill(autoPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if st := waitNewHandoffPID(t, newAuto, autoPID); st.Restarts < 1 {
		t.Fatalf("adopted process crash did not restart: %+v", st)
	}
	next.StartAutoStart()
	if newStopped.Status().State != StateStopped {
		t.Fatal("repeated autostart ignored preserved stop")
	}
}

func TestManagerAbortUpgradeResumesSameProcess(t *testing.T) {
	m := newHandoffManager(t)
	s := addHandoffService(t, m, "abort", false)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.AbortUpgrade(); m.StopAll() })
	pid := waitState(t, s, StateRunning, 3*time.Second).PID
	if err := m.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	if err := m.AbortUpgrade(); err != nil {
		t.Fatal(err)
	}
	if m.UpgradeInProgress() || s.Status().PID != pid {
		t.Fatal("abort changed business process")
	}
	if _, err := os.Stat(handoffManifestPath(m.paths)); !os.IsNotExist(err) {
		t.Fatal("abort left handoff manifest")
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = waitNewHandoffPID(t, s, pid)
}

func TestManagerHandoffRejectsUnstableStateAndMutations(t *testing.T) {
	m := newHandoffManager(t)
	s := addHandoffService(t, m, "stable", false)
	s.mu.Lock()
	s.state = StateBackoff
	s.mu.Unlock()
	if err := m.PrepareUpgrade(); err == nil {
		t.Fatal("accepted backoff")
	}
	if m.UpgradeInProgress() {
		t.Fatal("failed prepare left manager frozen")
	}
	s.mu.Lock()
	s.state = StateStopped
	s.mu.Unlock()
	if err := m.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.AbortUpgrade() })
	spec := &ServiceSpec{Name: "new", Exec: []string{"/bin/sleep", "1"}}
	if m.Add(spec) == nil {
		t.Fatal("Add accepted during handoff")
	}
	if _, err := m.Upsert(spec); err == nil {
		t.Fatal("Upsert accepted during handoff")
	}
	if m.Remove("stable") == nil {
		t.Fatal("Remove accepted during handoff")
	}
	if m.AddExisting(spec, 0, "") == nil {
		t.Fatal("AddExisting accepted during handoff")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_ = s.Start()
				_ = s.Stop()
				_ = m.List()
			}
		}()
	}
	wg.Wait()
	if s.Status().State != StateStopped {
		t.Fatal("mutation escaped freeze")
	}
}

func TestHealthResultFromBeforeHandoffCannotRestart(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&requests, 1) == 1 {
			close(entered)
			<-release
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	m := newHandoffManager(t)
	s := addHandoffService(t, m, "health", false)
	spec := *s.Spec()
	spec.HealthCheck = &HealthCheck{Type: "http", Target: server.URL, StartupGraceSeconds: 1, TimeoutSeconds: 5, RestartAfterFails: 1}
	if _, err := m.Upsert(&spec); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.AbortUpgrade(); m.StopAll() })
	pid := waitState(t, s, StateRunning, 3*time.Second).PID
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("health request not started")
	}
	if err := m.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	if err := m.AbortUpgrade(); err != nil {
		t.Fatal(err)
	}
	close(release)
	time.Sleep(1500 * time.Millisecond)
	if st := s.Status(); st.PID != pid || st.Restarts != 0 {
		t.Fatalf("stale health result restarted service: %+v", st)
	}
}

func startExternalHandoffProcess(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func TestAddExistingAdoptsExternalProcessAndSurvivesHandoff(t *testing.T) {
	cmd := startExternalHandoffProcess(t)
	pid := cmd.Process.Pid
	identity, err := processIdentity(pid)
	if err != nil {
		t.Fatal(err)
	}
	m := newHandoffManager(t)
	spec := &ServiceSpec{Name: "external", Exec: []string{"/bin/sleep", "60"}, Restart: RestartPolicy{Enabled: true, BackoffSeconds: 1}}
	if err := m.AddExisting(spec, pid, identity); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Get(spec.Name)
	if s.Status().PID != pid {
		t.Fatal("adoption started another process")
	}
	record, err := readProcessRecord(m.paths, spec.Name)
	if err != nil || !record.External {
		t.Fatalf("external identity not persisted: %+v %v", record, err)
	}
	if err := m.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	next := recoveredHandoffManager(t, m)
	next.StartAutoStart()
	adopted, _ := next.Get(spec.Name)
	if adopted.Status().PID != pid {
		t.Fatal("external handoff replaced process")
	}
	if err := adopted.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := processIdentity(pid); !os.IsNotExist(err) {
		t.Fatalf("external process not stopped: %v", err)
	}
	// The test runner shares this external child's original process group.
	if _, err := processIdentity(os.Getpid()); err != nil {
		t.Fatal("external stop affected caller process group")
	}
}

func TestAddExistingRegistrationAndConflictProtection(t *testing.T) {
	m := newHandoffManager(t)
	register := &ServiceSpec{Name: "registered", Exec: []string{"/bin/sleep", "60"}, AutoStart: true}
	if err := m.AddExisting(register, 0, ""); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Get(register.Name)
	if s.Status().State != StateStopped {
		t.Fatal("registration unexpectedly started process")
	}
	cmd := startExternalHandoffProcess(t)
	identity, err := processIdentity(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	bad := &ServiceSpec{Name: "bad", Exec: []string{"/bin/sleep", "60"}}
	if err := m.AddExisting(bad, cmd.Process.Pid, "wrong"); err == nil {
		t.Fatal("accepted wrong identity")
	}
	if _, err := os.Stat(m.paths.ServiceSpec("bad")); !os.IsNotExist(err) {
		t.Fatal("failed adoption left service spec")
	}
	first := &ServiceSpec{Name: "first", Exec: []string{"/bin/sleep", "60"}}
	if err := m.AddExisting(first, cmd.Process.Pid, identity); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.StopAll)
	second := &ServiceSpec{Name: "second", Exec: []string{"/bin/sleep", "60"}}
	if err := m.AddExisting(second, cmd.Process.Pid, identity); err == nil {
		t.Fatal("accepted duplicate PID")
	}
	if err := os.WriteFile(m.paths.ServiceSpec("blocked"), []byte("invalid existing definition"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := &ServiceSpec{Name: "blocked", Exec: []string{"/bin/sleep", "60"}}
	if err := m.AddExisting(blocked, 0, ""); err == nil {
		t.Fatal("overwrote invalid old service definition")
	}
	data, _ := os.ReadFile(m.paths.ServiceSpec("blocked"))
	if string(data) != "invalid existing definition" {
		t.Fatal("old definition changed")
	}
}

func TestRecoverProcessesFailsClosedForStaleOrCorruptRecord(t *testing.T) {
	for _, kind := range []string{"stale", "corrupt", "manifest"} {
		t.Run(kind, func(t *testing.T) {
			cmd := startExternalHandoffProcess(t)
			identity, err := processIdentity(cmd.Process.Pid)
			if err != nil {
				t.Fatal(err)
			}
			m := newHandoffManager(t)
			s := addHandoffService(t, m, "unsafe", true)
			record := &processRecord{Version: 1, Name: "unsafe", PID: cmd.Process.Pid, Identity: identity, StartedAt: time.Now()}
			if kind == "stale" {
				record.Identity = "other-creation"
			}
			if err := writeProcessRecord(m.paths, record); err != nil {
				t.Fatal(err)
			}
			if kind == "corrupt" {
				if err := os.WriteFile(processRecordPath(m.paths, "unsafe"), []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "manifest" {
				if err := os.WriteFile(handoffManifestPath(m.paths), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.RecoverProcesses(); err == nil {
				t.Fatal("unsafe recovery accepted")
			}
			m.StartAutoStart()
			if err := s.Start(); err == nil {
				t.Fatal("failed recovery allowed duplicate Start")
			}
			if err := s.Stop(); err == nil {
				t.Fatal("failed recovery allowed PID-only Stop")
			}
			if actual, err := processIdentity(cmd.Process.Pid); err != nil || actual != identity {
				t.Fatalf("unrelated process changed: %s %v", actual, err)
			}
		})
	}
}

func TestRecoverExitedRecordAndCrashDuringHandoff(t *testing.T) {
	t.Run("exited record", func(t *testing.T) {
		cmd := exec.Command("/bin/sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		identity, err := processIdentity(cmd.Process.Pid)
		if err != nil {
			t.Fatal(err)
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		m := newHandoffManager(t)
		s := addHandoffService(t, m, "exited", false)
		if err := writeProcessRecord(m.paths, &processRecord{Version: 1, Name: "exited", PID: cmd.Process.Pid, Identity: identity, StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if err := m.RecoverProcesses(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(processRecordPath(m.paths, "exited")); !os.IsNotExist(err) {
			t.Fatal("exited record not cleaned")
		}
		if s.Status().State != StateStopped {
			t.Fatal("exited process was started")
		}
	})
	t.Run("crash while detached", func(t *testing.T) {
		old := newHandoffManager(t)
		s := addHandoffService(t, old, "crashed", false)
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		pid := waitState(t, s, StateRunning, 3*time.Second).PID
		if err := old.PrepareUpgrade(); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := processIdentity(pid); os.IsNotExist(err) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		next := recoveredHandoffManager(t, old)
		next.StartAutoStart()
		adopted, _ := next.Get("crashed")
		if st := waitNewHandoffPID(t, adopted, pid); st.Restarts < 1 {
			t.Fatal("crash during handoff lost restart policy")
		}
	})
}

func TestProcessRecordPermissionsAndStoppedManifest(t *testing.T) {
	m := newHandoffManager(t)
	_ = addHandoffService(t, m, "stopped", true)
	if err := m.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	defer m.AbortUpgrade()
	fi, err := os.Stat(handoffManifestPath(m.paths))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("manifest permissions=%o", fi.Mode().Perm())
	}
	fi, err = os.Stat(filepath.Join(m.paths.Base, "run"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("run permissions=%o", fi.Mode().Perm())
	}
	data, _ := os.ReadFile(handoffManifestPath(m.paths))
	var manifest handoffManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Services["stopped"].State != StateStopped || strings.Contains(string(data), "token") {
		t.Fatalf("unexpected manifest: %s", data)
	}
}

func TestHandoffPreservesDailyRestartStamp(t *testing.T) {
	m := newHandoffManager(t)
	s := addHandoffService(t, m, "daily", false)
	now := time.Date(2026, 9, 22, 12, 30, 0, 0, time.Local)
	spec := *s.Spec()
	spec.DailyRestart = now.Format("15:04")
	if _, err := m.Upsert(&spec); err != nil {
		t.Fatal(err)
	}
	if len(m.dailyRestartsDue(now)) != 1 {
		t.Fatal("initial daily restart missing")
	}
	if err := m.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	if len(m.dailyRestartsDue(now.Add(24*time.Hour))) != 0 {
		t.Fatal("scheduler ran during handoff")
	}
	next := recoveredHandoffManager(t, m)
	next.StartAutoStart()
	if len(next.dailyRestartsDue(now.Add(20*time.Second))) != 0 {
		t.Fatal("same-minute handoff repeated daily restart")
	}
	if len(next.dailyRestartsDue(now.Add(24*time.Hour))) != 1 {
		t.Fatal("handoff suppressed future daily restart")
	}
}

func TestRecoverRejectsDuplicateProcessRecords(t *testing.T) {
	cmd := startExternalHandoffProcess(t)
	identity, err := processIdentity(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	m := newHandoffManager(t)
	for _, name := range []string{"first-record", "second-record"} {
		_ = addHandoffService(t, m, name, true)
		if err := writeProcessRecord(m.paths, &processRecord{Version: 1, Name: name, PID: cmd.Process.Pid, Identity: identity, StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.RecoverProcesses(); err == nil {
		t.Fatal("two services adopted one process")
	}
	if actual, err := processIdentity(cmd.Process.Pid); err != nil || actual != identity {
		t.Fatal("duplicate record validation touched the process")
	}
}

func TestRecoverRecreatesMissingRecordBeforeConsumingManifest(t *testing.T) {
	old := newHandoffManager(t)
	s := addHandoffService(t, old, "manifest-only", false)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	pid := waitState(t, s, StateRunning, 3*time.Second).PID
	if err := old.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(processRecordPath(old.paths, "manifest-only")); err != nil {
		t.Fatal(err)
	}
	next := recoveredHandoffManager(t, old)
	next.StartAutoStart()
	record, err := readProcessRecord(old.paths, "manifest-only")
	if err != nil || record.PID != pid {
		t.Fatalf("record was not restored: %+v %v", record, err)
	}
}
