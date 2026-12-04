package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type helperFixture struct {
	plan     *UpgradePlan
	path     string
	ops      upgradeHelperOps
	starts   []string
	stops    []int
	services int
}

func newHelperFixture(t *testing.T) *helperFixture {
	t.Helper()
	dir := t.TempDir()
	target, suffix := filepath.Join(dir, "jarpilot-server"), ""
	if runtime.GOOS == "windows" {
		target += ".exe"
		suffix = ".exe"
	}
	id := strings.Repeat("a", 32)
	sum := sha256.Sum256([]byte("new executable"))
	p := &UpgradePlan{ID: id, State: "preparing", PreviousVersion: "0.20.0", NewVersion: "0.21.0",
		SHA256: hex.EncodeToString(sum[:]), Target: target, Staged: target + ".new-" + id + suffix,
		Backup: target + ".old-" + id, Helper: target + ".upgrade-helper-" + id + suffix,
		DataDir: filepath.Join(dir, "data"), Mode: "foreground", ParentPID: os.Getpid() + 1000000}
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{p.Target: "old executable", p.Staged: "new executable", p.Helper: "helper executable"} {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := &helperFixture{plan: p, path: filepath.Join(p.DataDir, "server-upgrade.json"), ops: defaultUpgradeHelperOps()}
	if err := saveUpgradePlan(f.path, p); err != nil {
		t.Fatal(err)
	}
	f.ops.executable = func() (string, error) { return p.Helper, nil }
	f.ops.waitMarker = func(string, string, time.Duration) error { return nil }
	f.ops.waitExit = func(int, time.Duration) error { return nil }
	f.ops.stopService = func(*UpgradePlan) error { f.services++; return nil }
	f.ops.start = func(p *UpgradePlan) (*upgradeChild, error) {
		f.starts = append(f.starts, p.State)
		body := "new executable"
		if p.State == "rolling_back" {
			body = "old executable"
		}
		assertHelperFile(t, p.Target, body)
		return &upgradeChild{pid: 1000 + len(f.starts)}, nil
	}
	f.ops.stop = func(_ *UpgradePlan, child *upgradeChild) error {
		pid := 0
		if child != nil {
			pid = child.pid
		}
		f.stops = append(f.stops, pid)
		return nil
	}
	f.ops.waitReady = func(_ string, p *UpgradePlan, child *upgradeChild) (*upgradeReady, error) {
		version := p.NewVersion
		if p.State == "rolling_back" {
			version = p.PreviousVersion
		}
		return &upgradeReady{RunID: p.RunID, Version: version, PID: child.pid}, nil
	}
	return f
}

func assertHelperFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("file %s=%q error=%v want=%q", filepath.Base(path), data, err, want)
	}
}

func helperState(t *testing.T, f *helperFixture) *UpgradePlan {
	t.Helper()
	p, err := loadUpgradePlan(f.path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUpgradeHelperSuccessfulReplacement(t *testing.T) {
	for _, mode := range []string{"foreground", "service"} {
		t.Run(mode, func(t *testing.T) {
			f := newHelperFixture(t)
			f.plan.Mode = mode
			if err := saveUpgradePlan(f.path, f.plan); err != nil {
				t.Fatal(err)
			}
			if err := runUpgradeHelperWithOps(f.path, f.ops); err != nil {
				t.Fatal(err)
			}
			p := helperState(t, f)
			if p.State != "succeeded" || p.RunID != p.ID+"-new" {
				t.Fatalf("unexpected plan: %+v", p)
			}
			assertHelperFile(t, p.Target, "new executable")
			assertHelperFile(t, p.Backup, "old executable")
			assertHelperFile(t, f.path+".helper-ready", p.ID)
			if len(f.starts) != 1 || len(f.stops) != 0 || mode == "service" && f.services != 1 {
				t.Fatalf("starts=%v stops=%v serviceStops=%d", f.starts, f.stops, f.services)
			}
		})
	}
}

// systemd 219 (CentOS 7) rejects every other option the helper could be given.
func TestUpgradeHelperSystemdArguments(t *testing.T) {
	got := upgradeSystemdHelperArgs("/data & config/server-upgrade.json", &UpgradePlan{ID: "abc", Helper: "/opt/jar pilot/helper"})
	want := "--unit=jarpilot-server-upgrade-abc|/opt/jar pilot/helper|_finish-upgrade|--plan|/data & config/server-upgrade.json"
	if strings.Join(got, "|") != want {
		t.Fatalf("systemd-run arguments = %q", got)
	}
}

func TestUpgradeHelperWaitsForCommitAndParentExit(t *testing.T) {
	for _, failure := range []string{"commit", "parent", "service-stop"} {
		t.Run(failure, func(t *testing.T) {
			f := newHelperFixture(t)
			switch failure {
			case "commit":
				f.ops.waitMarker = func(string, string, time.Duration) error { return errors.New("commit timeout") }
			case "parent":
				f.ops.waitExit = func(int, time.Duration) error { return errors.New("parent alive") }
			case "service-stop":
				f.plan.Mode = "service"
				if err := saveUpgradePlan(f.path, f.plan); err != nil {
					t.Fatal(err)
				}
				f.ops.stopService = func(*UpgradePlan) error { return errors.New("stop failed") }
			}
			if err := runUpgradeHelperWithOps(f.path, f.ops); err == nil {
				t.Fatal("expected failure")
			}
			if helperState(t, f).State != "failed" {
				t.Fatal("missing failure state")
			}
			assertHelperFile(t, f.plan.Target, "old executable")
			assertHelperFile(t, f.plan.Staged, "new executable")
			if len(f.starts) != 0 || len(f.stops) != 0 {
				t.Fatalf("touched processes: %v %v", f.starts, f.stops)
			}
			if _, err := os.Stat(f.plan.Backup); !os.IsNotExist(err) {
				t.Fatal("old executable moved before safe commit")
			}
		})
	}
}

func TestUpgradeHelperRollsBackReplacementAndStartupFailures(t *testing.T) {
	for _, failure := range []string{"backup-rename", "install-rename", "save-restarting", "start", "ready"} {
		t.Run(failure, func(t *testing.T) {
			f := newHelperFixture(t)
			switch failure {
			case "backup-rename", "install-rename":
				f.ops.rename = func(src, dst string) error {
					if failure == "backup-rename" && dst == f.plan.Backup || failure == "install-rename" && src == f.plan.Staged {
						return errors.New("rename failure")
					}
					return renameUpgradeFile(src, dst)
				}
			case "save-restarting":
				f.ops.save = func(path string, p *UpgradePlan) error {
					if p.State == "restarting" {
						return errors.New("save failure")
					}
					return saveCurrentUpgradePlan(path, p)
				}
			case "start":
				start := f.ops.start
				f.ops.start = func(p *UpgradePlan) (*upgradeChild, error) {
					if p.State == "restarting" {
						return nil, errors.New("new start failed")
					}
					return start(p)
				}
			case "ready":
				wait := f.ops.waitReady
				f.ops.waitReady = func(path string, p *UpgradePlan, c *upgradeChild) (*upgradeReady, error) {
					if p.State == "restarting" {
						return nil, errors.New("new ready timeout")
					}
					return wait(path, p, c)
				}
			}
			if err := runUpgradeHelperWithOps(f.path, f.ops); err != nil {
				t.Fatal(err)
			}
			p := helperState(t, f)
			if p.State != "rolled_back" || p.RunID != p.ID+"-rollback" {
				t.Fatalf("state=%s runID=%s", p.State, p.RunID)
			}
			assertHelperFile(t, p.Target, "old executable")
			assertHelperFile(t, p.Staged, "new executable")
			if failure != "backup-rename" {
				assertHelperFile(t, p.Backup, "old executable")
			}
			if failure == "ready" && (len(f.stops) != 1 || f.stops[0] != 1001) {
				t.Fatalf("did not stop exactly the new child: %v", f.stops)
			}
		})
	}
}

func TestUpgradeHelperPreservesBackupWhenRollbackFails(t *testing.T) {
	for _, failure := range []string{"stop", "restore", "old-start", "old-ready", "stash-new"} {
		t.Run(failure, func(t *testing.T) {
			f := newHelperFixture(t)
			wait := f.ops.waitReady
			f.ops.waitReady = func(path string, p *UpgradePlan, c *upgradeChild) (*upgradeReady, error) {
				if p.State == "restarting" || failure == "old-ready" {
					return nil, errors.New("readiness failed")
				}
				return wait(path, p, c)
			}
			switch failure {
			case "stop":
				f.ops.stop = func(*UpgradePlan, *upgradeChild) error { return errors.New("still running") }
			case "restore":
				f.ops.restore = func(string, string) error { return errors.New("restore failed") }
			case "old-start":
				start := f.ops.start
				f.ops.start = func(p *UpgradePlan) (*upgradeChild, error) {
					if p.State == "rolling_back" {
						return nil, errors.New("old start failed")
					}
					return start(p)
				}
			case "stash-new":
				f.ops.rename = func(src, dst string) error {
					if dst == f.plan.Staged {
						return errors.New("stash failed")
					}
					return renameUpgradeFile(src, dst)
				}
			}
			if err := runUpgradeHelperWithOps(f.path, f.ops); err == nil {
				t.Fatal("expected failure")
			}
			p := helperState(t, f)
			if p.State != "failed" || !strings.Contains(p.Message, p.Backup) {
				t.Fatalf("missing failure/recovery location: %+v", p)
			}
			assertHelperFile(t, p.Backup, "old executable")
			if failure == "stop" || failure == "stash-new" {
				assertHelperFile(t, p.Target, "new executable")
				if len(f.starts) != 1 {
					t.Fatal("restarted while new instance may be alive")
				}
			} else {
				assertHelperFile(t, p.Staged, "new executable")
			}
		})
	}
}

func TestUpgradeHelperRejectsInvalidPlanAndExecutable(t *testing.T) {
	for _, field := range []string{"id", "target", "staged", "backup", "helper", "data-dir", "parent", "hash", "running-exe", "backup-exists"} {
		t.Run(field, func(t *testing.T) {
			f := newHelperFixture(t)
			original := f.plan.Target
			switch field {
			case "id":
				f.plan.ID = "../bad"
			case "target":
				f.plan.Target = filepath.Join(t.TempDir(), "unrelated")
			case "staged":
				f.plan.Staged = f.plan.Target
			case "backup":
				f.plan.Backup = f.plan.Target
			case "helper":
				f.plan.Helper = f.plan.Target
			case "data-dir":
				f.plan.DataDir = "."
			case "parent":
				f.plan.ParentPID = os.Getpid()
			case "hash":
				f.plan.SHA256 = strings.Repeat("0", 64)
			case "running-exe":
				f.ops.executable = func() (string, error) { return f.plan.Target, nil }
			case "backup-exists":
				if err := os.WriteFile(f.plan.Backup, []byte("existing backup"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := saveUpgradePlan(f.path, f.plan); err != nil {
				t.Fatal(err)
			}
			if err := runUpgradeHelperWithOps(f.path, f.ops); err == nil {
				t.Fatal("invalid plan accepted")
			}
			if helperState(t, f).State != "preparing" {
				t.Fatal("unverified helper changed the journal")
			}
			assertHelperFile(t, original, "old executable")
			if len(f.starts) != 0 {
				t.Fatal("started with invalid plan")
			}
		})
	}
}

func TestUpgradeHelperDuplicateAndSupersededPlans(t *testing.T) {
	t.Run("duplicate", func(t *testing.T) {
		f := newHelperFixture(t)
		if err := os.WriteFile(f.path+".helper-"+f.plan.ID+".lock", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := runUpgradeHelperWithOps(f.path, f.ops); err == nil {
			t.Fatal("duplicate accepted")
		}
		if helperState(t, f).State != "preparing" {
			t.Fatal("overwrote active helper state")
		}
		assertHelperFile(t, f.plan.Target, "old executable")
	})
	t.Run("superseded", func(t *testing.T) {
		f := newHelperFixture(t)
		f.ops.waitMarker = func(string, string, time.Duration) error {
			p := *f.plan
			p.ID = strings.Repeat("b", 32)
			return saveUpgradePlan(f.path, &p)
		}
		if err := runUpgradeHelperWithOps(f.path, f.ops); err == nil {
			t.Fatal("superseded helper accepted")
		}
		if helperState(t, f).ID != strings.Repeat("b", 32) {
			t.Fatal("overwrote another upgrade")
		}
		assertHelperFile(t, f.plan.Target, "old executable")
	})
}

func TestUpgradeReadyRejectsStaleAndWrongInstances(t *testing.T) {
	f := newHelperFixture(t)
	f.plan.State, f.plan.RunID = "restarting", f.plan.ID+"-new"
	for _, tt := range []struct {
		name, run, version string
		pid, childPID      int
		want               bool
	}{
		{"ready", f.plan.RunID, f.plan.NewVersion, os.Getpid(), os.Getpid(), true},
		{"stale", "old-run", f.plan.NewVersion, os.Getpid(), os.Getpid(), false},
		{"version", f.plan.RunID, f.plan.PreviousVersion, os.Getpid(), os.Getpid(), false},
		{"child", f.plan.RunID, f.plan.NewVersion, os.Getpid(), os.Getpid() + 1, false},
		{"pid", f.plan.RunID, f.plan.NewVersion, 0, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data, _ := json.Marshal(upgradeReady{RunID: tt.run, Version: tt.version, PID: tt.pid})
			if err := atomicUpgradeFile(f.path+".ready", data); err != nil {
				t.Fatal(err)
			}
			_, err := waitUpgradeReadyFor(f.path, f.plan, &upgradeChild{pid: tt.childPID}, 0)
			if (err == nil) != tt.want {
				t.Fatalf("error=%v want ready=%v", err, tt.want)
			}
		})
	}
	f.plan.State, f.plan.RunID = "rolling_back", f.plan.ID+"-rollback"
	data, _ := json.Marshal(upgradeReady{RunID: f.plan.RunID, Version: f.plan.PreviousVersion, PID: os.Getpid()})
	if err := atomicUpgradeFile(f.path+".ready", data); err != nil {
		t.Fatal(err)
	}
	if _, err := waitUpgradeReadyFor(f.path, f.plan, nil, 0); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeMarkersAndProcessIdentity(t *testing.T) {
	f := newHelperFixture(t)
	if err := atomicUpgradeFile(f.path+".commit", []byte("old-id")); err != nil {
		t.Fatal(err)
	}
	if err := waitUpgradeMarker(f.path+".commit", f.plan.ID, 0); err == nil {
		t.Fatal("accepted stale commit")
	}
	if err := atomicUpgradeFile(f.path+".commit", []byte(f.plan.ID)); err != nil {
		t.Fatal(err)
	}
	if err := waitUpgradeMarker(f.path+".commit", f.plan.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := stopUpgradeTarget(f.plan, &upgradeChild{pid: os.Getpid()}); err == nil {
		t.Fatal("accepted unowned process")
	}
	if !upgradeProcessAlive(os.Getpid()) || upgradeProcessAlive(0) || upgradeProcessAlive(-1) {
		t.Fatal("invalid liveness handling")
	}
	if ok, _ := upgradeModeSupport("foreground"); !ok {
		t.Fatal("foreground unsupported")
	}
	if ok, _ := upgradeModeSupport("other"); ok {
		t.Fatal("unknown mode supported")
	}
	if err := renameUpgradeFile(f.plan.Staged, f.plan.Target); err == nil {
		t.Fatal("rename overwrote existing target")
	}
	assertHelperFile(t, f.plan.Target, "old executable")
	if err := restoreUpgradeFile(f.plan.Target, f.plan.Backup); err != nil {
		t.Fatal(err)
	}
	assertHelperFile(t, f.plan.Backup, "old executable")
	assertHelperFile(t, f.plan.Target, "old executable")
	if err := restoreUpgradeFile(f.plan.Staged, f.plan.Backup); err == nil {
		t.Fatal("restore overwrote backup")
	}
	assertHelperFile(t, f.plan.Backup, "old executable")
}

// Run as a system service the new Server's exit is not seen; the rollback
// message names the reason it wrote to server.log instead of only a timeout,
// and never a reason left there by an earlier start.
func TestUpgradeHelperRollbackNamesLoggedStartFailure(t *testing.T) {
	for _, tc := range []struct{ name, logged, want string }{
		{"new failure", "2026/12/04 09:01:00 控制端启动失败: 无法启用 HTTPS：私钥 a.key 设了密码\n", "就绪超时；新控制端日志：无法启用 HTTPS：私钥 a.key 设了密码"},
		{"nothing logged", "2026/12/04 09:01:00 jarpilot-server 启动\n", "就绪超时；已自动回滚"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHelperFixture(t)
			f.plan.Mode = "service"
			if err := saveUpgradePlan(f.path, f.plan); err != nil {
				t.Fatal(err)
			}
			logPath := NewPaths(f.plan.DataDir).ServerLog()
			if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(logPath, []byte("2026/12/04 09:00:00 控制端启动失败: 上一次的原因\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			start := f.ops.start
			f.ops.start = func(p *UpgradePlan) (*upgradeChild, error) {
				if p.State == "restarting" {
					log, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
					if err != nil {
						t.Fatal(err)
					}
					log.WriteString(tc.logged)
					log.Close()
				}
				return start(p)
			}
			wait := f.ops.waitReady
			f.ops.waitReady = func(path string, p *UpgradePlan, c *upgradeChild) (*upgradeReady, error) {
				if p.State == "restarting" {
					return nil, errors.New("等待控制端版本 0.21.0 就绪超时")
				}
				return wait(path, p, c)
			}
			if err := runUpgradeHelperWithOps(f.path, f.ops); err != nil {
				t.Fatal(err)
			}
			p := helperState(t, f)
			if p.State != "rolled_back" || !strings.Contains(p.Message, tc.want) || strings.Contains(p.Message, "上一次") {
				t.Fatalf("state=%s message=%s", p.State, p.Message)
			}
		})
	}
}
