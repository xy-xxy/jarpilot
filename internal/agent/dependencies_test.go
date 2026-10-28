package agent

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testDependencyManager(t *testing.T) *Manager {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	m := NewManager(&AgentConfig{}, paths)
	t.Cleanup(m.StopAll)
	return m
}

func dependencySpec(name string, deps ...string) *ServiceSpec {
	return &ServiceSpec{Name: name, Exec: []string{"/bin/sleep", "30"}, DependsOn: deps}
}

func TestStartWithDependenciesStartsMissingPrerequisite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sleep")
	}
	m := testDependencyManager(t)
	if err := m.Add(dependencySpec("B")); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(dependencySpec("A", "B")); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWithDependencies("A"); err != nil {
		t.Fatal(err)
	}
	b, _ := m.Get("B")
	a, _ := m.Get("A")
	bst := b.Status()
	if bst.State != StateRunning || bst.PID == 0 {
		t.Fatalf("B was not running before A start returned: %+v", bst)
	}
	var ast Status
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		ast = a.Status()
		if ast.State == StateRunning {
			break
		}
	}
	if ast.State != StateRunning {
		t.Fatalf("A did not start: %+v", ast)
	}
	if ast.StartedAt.Before(bst.StartedAt) {
		t.Fatalf("A started before B: A=%s B=%s", ast.StartedAt, bst.StartedAt)
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWithDependencies("A"); err != nil {
		t.Fatal(err)
	}
	if now := b.Status(); now.PID != bst.PID {
		t.Fatalf("running B was restarted: %d -> %d", bst.PID, now.PID)
	}
}

func TestAutoStartHonorsDependencyBeforeNumericOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sleep")
	}
	m := testDependencyManager(t)
	a := dependencySpec("A", "B")
	a.AutoStart, a.StartOrder = true, -10
	b := dependencySpec("B")
	b.AutoStart, b.StartOrder = true, 10
	if err := m.Add(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(b); err != nil {
		t.Fatal(err)
	}
	m.StartAutoStart()
	as, _ := m.Get("A")
	bs, _ := m.Get("B")
	bst := bs.Status()
	if bst.State != StateRunning {
		t.Fatalf("B was not running when A was started: %+v", bst)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		ast := as.Status()
		if ast.State == StateRunning {
			if ast.StartedAt.Before(bst.StartedAt) {
				t.Fatalf("A started before B: A=%s B=%s", ast.StartedAt, bst.StartedAt)
			}
			return
		}
	}
	t.Fatal("A did not auto-start")
}

func TestRunningDependencyIsLeftAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sleep")
	}
	m := testDependencyManager(t)
	if err := m.Add(dependencySpec("B")); err != nil {
		t.Fatal(err)
	}
	b, _ := m.Get("B")
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if state, _, _ := b.startState(); state == StateRunning {
			break
		}
	}
	before := b.Status()
	if before.State != StateRunning {
		t.Fatalf("B did not start: %+v", before)
	}
	if _, err := m.Upsert(dependencySpec("B", "C")); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(dependencySpec("A", "B")); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWithDependencies("A"); err != nil {
		t.Fatalf("running B should satisfy A without starting missing C: %v", err)
	}
	if after := b.Status(); after.PID != before.PID {
		t.Fatalf("B restarted: %d -> %d", before.PID, after.PID)
	}
	a, _ := m.Get("A")
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if state, _, _ := a.startState(); state == StateRunning {
			break
		}
	}
	if err := m.Remove("B"); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWithDependencies("A"); err != nil {
		t.Fatalf("already running A should remain untouched: %v", err)
	}
}

func TestStartWithDependenciesRejectsMissingAndCycles(t *testing.T) {
	m := testDependencyManager(t)
	if err := m.Add(dependencySpec("A", "B")); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWithDependencies("A"); err == nil || !strings.Contains(err.Error(), "B 不存在") {
		t.Fatalf("missing B: %v", err)
	}
	if _, err := m.Upsert(dependencySpec("B", "A")); err == nil || !strings.Contains(err.Error(), "循环") {
		t.Fatalf("cycle accepted: %v", err)
	}
	a, _ := m.Get("A")
	if st := a.Status(); st.State != StateStopped {
		t.Fatalf("A started despite invalid dependency: %+v", st)
	}
	if _, err := m.Get("B"); err == nil {
		t.Fatal("cyclic B was saved")
	}
}

func TestStartWithDependenciesStopsOnPrerequisiteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix executable path")
	}
	m := testDependencyManager(t)
	b := dependencySpec("B")
	b.Exec[0] = filepath.Join(m.paths.Base, "missing-binary")
	if err := m.Add(b); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(dependencySpec("A", "B")); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWithDependencies("A"); err == nil || !strings.Contains(err.Error(), "B") {
		t.Fatalf("failed B did not block A: %v", err)
	}
	a, _ := m.Get("A")
	if st := a.Status(); st.State != StateStopped {
		t.Fatalf("A started after B failure: %+v", st)
	}
}

func TestDependencySpecValidation(t *testing.T) {
	for _, deps := range [][]string{{"A"}, {"B", "B"}, {"invalid name"}} {
		if err := dependencySpec("A", deps...).Validate(); err == nil {
			t.Errorf("invalid dependencies accepted: %v", deps)
		}
	}
}
