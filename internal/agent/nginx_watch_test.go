//go:build !windows

package agent

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// watchedCrest is a Connector with the fake Crest configured to be started
// again when it ends.
func watchedCrest(t *testing.T) (*Connector, string) {
	t.Helper()
	setNginxStartSettle(t, 500*time.Millisecond)
	c := testConnector(t, nil)
	ng := testCrest(t, "")
	ng.AutoRestart = true
	if out, err := c.NginxSet(ng); err != nil || out["watch_armed"] != false {
		t.Fatalf("settings: %+v %v", out, err)
	}
	return c, filepath.Dir(ng.Bin)
}

func nginxExec(t *testing.T, c *Connector, op string) map[string]any {
	t.Helper()
	out, err := c.NginxExec(proto.NginxExecPayload{Op: op})
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out
}

// startProxy starts it as the page does and returns its PID.
func startProxy(t *testing.T, c *Connector) int {
	t.Helper()
	if out := nginxExec(t, c, "start"); out["ok"] != true || !strings.Contains(out["output"].(string), "已在后台启动（已开启异常退出自动拉起）") {
		t.Fatalf("start: %+v", out)
	}
	return runningProxy(t, c)
}

func runningProxy(t *testing.T, c *Connector) int {
	t.Helper()
	pid := 0
	waitFor(t, func() bool {
		var running bool
		running, pid, _ = c.nginxProc(c.nginxCfg().Resolved(), true)
		return running
	}, "the proxy to run")
	return pid
}

func wantWatch(t *testing.T, c *Connector, want map[string]any) map[string]any {
	t.Helper()
	got, err := c.NginxGet()
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range want {
		if got["watch_"+key] != value {
			t.Fatalf("watch_%s = %v, want %v (%+v)", key, got["watch_"+key], value, got)
		}
	}
	return got
}

func proxyRuns(dir string) int {
	data, _ := os.ReadFile(filepath.Join(dir, "runs.txt"))
	return strings.Count(string(data), "\n")
}

func nextAgent(t *testing.T, c *Connector) *Connector {
	t.Helper()
	cfg, err := LoadAgentConfig(c.paths.AgentConfig())
	if err != nil {
		t.Fatal(err)
	}
	next, err := NewConnector(cfg, NewManager(cfg, c.paths), c.paths)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func retryNow(c *Connector) {
	c.nginxWatchMu.Lock()
	defer c.nginxWatchMu.Unlock()
	c.nginxWatch.nextRetry = time.Now().Add(-time.Second)
}

func TestNginxWatchStartsTheProxyAgain(t *testing.T) {
	c, dir := watchedCrest(t)
	// Set up but never started: not for the Agent to start.
	c.nginxWatchStep()
	if proxyRuns(dir) != 0 {
		t.Fatal("started a proxy nobody had started")
	}
	first := startProxy(t, c)
	wantWatch(t, c, map[string]any{"armed": true, "manual_stop": false, "restarts": 0})
	c.nginxWatchStep()
	if proxyRuns(dir) != 1 {
		t.Fatal("started a second one beside the one running")
	}
	for restarts := 1; restarts <= 2; restarts++ {
		killProxy(t, first)
		c.nginxWatchStep()
		second := runningProxy(t, c)
		if second == first {
			t.Fatal("not a new process")
		}
		got := wantWatch(t, c, map[string]any{"armed": true, "restarts": restarts, "failures": 0, "last_error": "", "retry_in_sec": int64(0)})
		if got["running"] != true {
			t.Fatalf("status: %+v", got)
		}
		first = second
	}
}

func TestNginxWatchLeavesAStoppedProxyAlone(t *testing.T) {
	c, dir := watchedCrest(t)
	writeTestFile(t, filepath.Join(dir, "crest.yml"), "slow-stop")
	pid := startProxy(t, c)
	if out := nginxExec(t, c, "stop"); out["ok"] != true {
		t.Fatalf("stop: %+v", out)
	}
	// The stop returned while the proxy is still ending.
	if !processAlive(pid) {
		t.Fatal("the fake proxy ended too fast for this test")
	}
	c.nginxWatchStep()
	wantWatch(t, c, map[string]any{"armed": false, "manual_stop": true})
	waitFor(t, func() bool { return !processAlive(pid) }, "the proxy to stop")
	for i := 0; i < 3; i++ {
		c.nginxWatchStep()
	}
	// Not after the Agent restarted, either.
	next := nextAgent(t, c)
	next.nginxWatchStep()
	if proxyRuns(dir) != 1 {
		t.Fatal("a stopped proxy was started again")
	}
	wantWatch(t, next, map[string]any{"armed": false, "manual_stop": true, "restarts": 0})

	pid = startProxy(t, next)
	wantWatch(t, next, map[string]any{"armed": true, "manual_stop": false})
	killProxy(t, pid)
	next.nginxWatchStep()
	runningProxy(t, next)
	wantWatch(t, next, map[string]any{"restarts": 1})

	// A stop that fails still says what the user wants.
	if err := os.Remove(filepath.Join(dir, "crest")); err != nil {
		t.Fatal(err)
	}
	if _, err := next.NginxExec(proto.NginxExecPayload{Op: "stop"}); err == nil {
		t.Fatal("stopped without the program")
	}
	wantWatch(t, next, map[string]any{"armed": false, "manual_stop": true})
}

// A stopped proxy may take a while to finish its requests. Settings saved in
// that time see it running, but must not take it over again.
func TestNginxWatchSettingsSavedWhileStopping(t *testing.T) {
	c, dir := watchedCrest(t)
	pid := startProxy(t, c)
	wantWatch(t, c, map[string]any{"armed": true, "manual_stop": false})
	// Held, it acts on the stop only once let go, however slow the machine.
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	if out := nginxExec(t, c, "stop"); out["ok"] != true {
		t.Fatalf("stop: %+v", out)
	}
	stopped := map[string]any{"armed": false, "manual_stop": true, "restarts": 0}
	wantWatch(t, c, stopped)

	ng := *c.nginxCfg()
	ng.ConsoleURL = "http://127.0.0.1:8899/ui?token=changed"
	out, err := c.NginxSet(ng)
	if err != nil || out["running"] != true || c.nginxCfg().ConsoleURL != ng.ConsoleURL {
		t.Fatalf("saved while stopping: %+v %v", out, err)
	}
	wantWatch(t, c, stopped)
	c.nginxWatchStep()
	wantWatch(t, c, stopped)

	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !processAlive(pid) }, "the proxy to stop")
	c.nginxWatchStep()
	next := nextAgent(t, c)
	next.nginxWatchStep()
	if proxyRuns(dir) != 1 {
		t.Fatal("a stopped proxy was started again after its settings were saved")
	}
	wantWatch(t, c, stopped)
	wantWatch(t, next, stopped)

	// Started on the page, it is looked after again.
	startProxy(t, c)
	wantWatch(t, c, map[string]any{"armed": true, "manual_stop": false})
}

func TestNginxWatchAcrossAgentAndMachineRestarts(t *testing.T) {
	c, dir := watchedCrest(t)
	pid := startProxy(t, c)

	// Upgraded: the next Agent takes over the process as it runs.
	upgraded := nextAgent(t, c)
	upgraded.nginxWatchStep()
	if got := runningProxy(t, upgraded); got != pid || proxyRuns(dir) != 1 {
		t.Fatalf("PID %d after the upgrade, was %d; %d runs", got, pid, proxyRuns(dir))
	}
	wantWatch(t, upgraded, map[string]any{"armed": true, "restarts": 0})

	// While an upgrade hands over, nothing is started.
	killProxy(t, pid)
	if err := upgraded.mgr.BeginUpgradePending(); err != nil {
		t.Fatal(err)
	}
	upgraded.nginxWatchStep()
	if proxyRuns(dir) != 1 {
		t.Fatal("started during an Agent upgrade")
	}
	wantWatch(t, upgraded, map[string]any{"armed": true, "failures": 0})
	upgraded.mgr.EndUpgradePending()

	// The machine restarted: the proxy is gone, the file says it should run.
	booted := nextAgent(t, c)
	booted.nginxWatchStep()
	if runningProxy(t, booted) == pid || proxyRuns(dir) != 2 {
		t.Fatalf("after the machine restarted: %d runs", proxyRuns(dir))
	}
	wantWatch(t, booted, map[string]any{"armed": true, "restarts": 1})

	// A state file that cannot be read starts nothing by itself.
	killProxy(t, runningProxy(t, booted))
	writeTestFile(t, c.nginxWatchPath(), "{")
	damaged := nextAgent(t, c)
	damaged.nginxWatchStep()
	if proxyRuns(dir) != 2 {
		t.Fatal("started without knowing that it should run")
	}
}

// A forward-dialled Agent, which has no server_url, looks after the proxy
// too; ending the Agent does not end the proxy.
func TestNginxWatchRunsInAForwardDialledAgent(t *testing.T) {
	ng := testCrest(t, "")
	ng.AutoRestart = true
	dir := filepath.Dir(ng.Bin)
	paths := NewPaths(t.TempDir())
	cfg := &AgentConfig{ListenAddr: availableStartupAddress(t), ControlListen: availableStartupAddress(t), Token: "secret", Nginx: &ng}
	if err := SaveAgentConfig(paths.AgentConfig(), cfg); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(paths.Base, "nginx_watch.json"), `{"armed":true,"manual_stop":false}`)
	agent := exec.Command(linkTestProgram(t, t.TempDir(), "old-agent"), "serve", paths.Base)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	defer func() {
		if !ended {
			_ = agent.Process.Kill()
			_ = agent.Wait()
		}
	}()
	pidFile := filepath.Join(dir, "crest.pid")
	alive := func() bool { pid := readPID(pidFile); return pid > 0 && processAlive(pid) }
	waitFor(t, alive, "the Agent to start the proxy")
	_ = agent.Process.Signal(syscall.SIGKILL)
	_ = agent.Wait()
	ended = true
	size := fileSize(filepath.Join(dir, "log", "console.log"))
	waitFor(t, func() bool { return fileSize(filepath.Join(dir, "log", "console.log")) > size+100 }, "output after the Agent ended")
	if !alive() || proxyRuns(dir) != 1 {
		t.Fatalf("the proxy ended with the Agent; %d runs", proxyRuns(dir))
	}
}

func TestNginxWatchBacksOffWhenStartsFail(t *testing.T) {
	c, dir := watchedCrest(t)
	conf := filepath.Join(dir, "crest.yml")
	killProxy(t, startProxy(t, c))
	writeTestFile(t, conf, "broken")
	nginxStartSettle = 20 * time.Second // ends by itself, however slow the machine
	for failures, limit := 1, int64(5); failures <= 3; failures, limit = failures+1, limit*2 {
		c.nginxWatchStep()
		got := wantWatch(t, c, map[string]any{"armed": true, "failures": failures, "restarts": 0, "last_error": "config error: unknown directive"})
		if wait := got["watch_retry_in_sec"].(int64); wait <= limit/2 || wait > limit {
			t.Fatalf("failure %d: next try in %d s, want up to %d", failures, wait, limit)
		}
		c.nginxWatchStep() // not due yet
		if proxyRuns(dir) != 1+failures {
			t.Fatalf("%d runs after %d failures", proxyRuns(dir), failures)
		}
		retryNow(c)
	}
	nginxStartSettle = 500 * time.Millisecond
	writeTestFile(t, conf, "")
	c.nginxWatchStep()
	runningProxy(t, c)
	wantWatch(t, c, map[string]any{"armed": true, "failures": 0, "restarts": 1, "last_error": "", "retry_in_sec": int64(0)})

	// A start on the page that fails does not switch the watch on.
	if out := nginxExec(t, c, "stop"); out["ok"] != true {
		t.Fatalf("stop: %+v", out)
	}
	waitFor(t, func() bool { running, _, _ := c.nginxProc(c.nginxCfg().Resolved(), true); return !running }, "the proxy to stop")
	writeTestFile(t, conf, "broken")
	nginxStartSettle = 20 * time.Second
	if out := nginxExec(t, c, "start"); out["ok"] != false {
		t.Fatalf("broken start: %+v", out)
	}
	wantWatch(t, c, map[string]any{"armed": false, "manual_stop": true})
}

// A proxy whose state cannot be read looks stopped. Starting another beside
// it every few seconds would pile them up, where the port allows it.
func TestNginxWatchDoesNotStartASecondBesideOneItCannotSee(t *testing.T) {
	c, dir := watchedCrest(t)
	writeTestFile(t, filepath.Join(dir, "crest.yml"), "no-status")
	if out := nginxExec(t, c, "start"); out["ok"] != true {
		t.Fatalf("start: %+v", out)
	}
	waitFor(t, func() bool { return proxyRuns(dir) == 1 && readPID(filepath.Join(dir, "crest.pid")) > 0 }, "the proxy to run")
	for failures := 1; failures <= 2; failures++ {
		c.nginxWatchStep()
		got := wantWatch(t, c, map[string]any{"failures": failures, "restarts": 0})
		if text := got["watch_last_error"].(string); !strings.Contains(text, "没有重复启动") {
			t.Fatalf("reason: %s", text)
		}
		retryNow(c)
	}
	if proxyRuns(dir) != 1 {
		t.Fatalf("%d of them started", proxyRuns(dir))
	}
	// It ended after all.
	killProxy(t, readPID(filepath.Join(dir, "crest.pid")))
	waitFor(t, func() bool { return c.nginxForeground(c.nginxCfg().Resolved()) == nil }, "the Agent to see it end")
	writeTestFile(t, filepath.Join(dir, "crest.yml"), "")
	c.nginxWatchStep()
	runningProxy(t, c)
	wantWatch(t, c, map[string]any{"failures": 0, "restarts": 1})
}

// nginx on Linux and macOS goes to the background: a start counts once its
// master is seen.
func TestNginxWatchWithADaemon(t *testing.T) {
	setNginxStartSettle(t, 20*time.Second)
	c := testConnector(t, nil)
	prefix := filepath.Join(t.TempDir(), "nginx")
	bin := linkTestProgram(t, prefix, "nginx")
	if err := os.Mkdir(filepath.Join(prefix, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(prefix, "logs", "nginx.pid")
	t.Cleanup(func() {
		if pid := readPID(pidFile); pid > 0 && processAlive(pid) {
			killProxy(t, pid)
		}
	})
	if _, err := c.NginxSet(NginxConfig{Type: "nginx", Bin: bin, Prefix: prefix, AutoRestart: true}); err != nil {
		t.Fatal(err)
	}
	pid := startProxy(t, c)
	c.nginxWatchStep()
	wantWatch(t, c, map[string]any{"armed": true, "failures": 0, "restarts": 0})
	killProxy(t, pid)
	// The launcher says it went well, but its master does not stay.
	writeTestFile(t, filepath.Join(prefix, "dies"), "")
	c.nginxWatchStep()
	if got := wantWatch(t, c, map[string]any{"failures": 1, "restarts": 0}); !strings.Contains(got["watch_last_error"].(string), "没有检测到运行中的进程") {
		t.Fatalf("reason: %v", got["watch_last_error"])
	}
	if err := os.Remove(filepath.Join(prefix, "dies")); err != nil {
		t.Fatal(err)
	}
	retryNow(c)
	c.nginxWatchStep()
	// A slow machine may take longer than the moment a start waits; the next
	// look finds it then.
	if runningProxy(t, c) == pid {
		t.Fatal("not a new process")
	}
	c.nginxWatchStep()
	wantWatch(t, c, map[string]any{"armed": true, "failures": 0, "last_error": ""})
}

func TestNginxWatchFollowsTheSettings(t *testing.T) {
	setNginxStartSettle(t, 500*time.Millisecond)
	c := testConnector(t, nil)
	ng := testCrest(t, "")
	dir := filepath.Dir(ng.Bin)
	if _, err := c.NginxSet(ng); err != nil {
		t.Fatal(err)
	}
	if out := nginxExec(t, c, "start"); out["ok"] != true || !strings.Contains(out["output"].(string), "未开启异常退出自动拉起") {
		t.Fatalf("start: %+v", out)
	}
	pid := runningProxy(t, c)

	// On while it runs: looked after from now on, and kept in agent.yaml.
	ng.AutoRestart = true
	out, err := c.NginxSet(ng)
	if err != nil || out["watch_armed"] != true || !out["config"].(NginxConfig).AutoRestart || !out["raw"].(NginxConfig).AutoRestart {
		t.Fatalf("switched on: %+v %v", out, err)
	}
	if cfg, err := LoadAgentConfig(c.paths.AgentConfig()); err != nil || !cfg.Nginx.AutoRestart {
		t.Fatalf("agent.yaml: %+v %v", cfg, err)
	}
	// Off: it runs on, and is not started when it ends.
	ng.AutoRestart = false
	if out, err = c.NginxSet(ng); err != nil || out["watch_armed"] != false || out["watch_manual_stop"] != false || out["running"] != true {
		t.Fatalf("switched off: %+v %v", out, err)
	}
	killProxy(t, pid)
	c.nginxWatchStep()
	if proxyRuns(dir) != 1 {
		t.Fatal("started with the watch off")
	}

	// Settings saved while a watched proxy is down keep it watched; another
	// program has to be started first.
	ng.AutoRestart = true
	if _, err := c.NginxSet(ng); err != nil {
		t.Fatal(err)
	}
	killProxy(t, startProxy(t, c))
	if out, err = c.NginxSet(ng); err != nil || out["watch_armed"] != true {
		t.Fatalf("saved while down: %+v %v", out, err)
	}
	other := testCrest(t, "")
	other.AutoRestart = true
	if out, err = c.NginxSet(other); err != nil || out["watch_armed"] != false {
		t.Fatalf("another program: %+v %v", out, err)
	}
	c.nginxWatchStep()
	if proxyRuns(filepath.Dir(other.Bin)) != 0 {
		t.Fatal("started a program nobody had started")
	}
}

// A start or stop with the watch off is not for the watch to remember: once
// switched on with the proxy down, it waits for the next start.
func TestNginxWatchSwitchedOnWhileDownWaitsForAStart(t *testing.T) {
	setNginxStartSettle(t, 500*time.Millisecond)
	idle := map[string]any{"armed": false, "manual_stop": false}
	for _, tc := range []struct {
		name string
		end  func(*testing.T, *Connector, int)
	}{
		{"ended by itself", func(t *testing.T, c *Connector, pid int) { killProxy(t, pid) }},
		{"stopped", func(t *testing.T, c *Connector, pid int) {
			if out := nginxExec(t, c, "stop"); out["ok"] != true {
				t.Fatalf("stop: %+v", out)
			}
			waitFor(t, func() bool { return !processAlive(pid) }, "the proxy to stop")
		}},
		// What an earlier Agent may have left in the state file.
		{"state left armed", func(t *testing.T, c *Connector, pid int) { killProxy(t, pid); c.setNginxWatch(true, false) }},
		{"state left stopped", func(t *testing.T, c *Connector, pid int) { killProxy(t, pid); c.setNginxWatch(false, true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testConnector(t, nil)
			ng := testCrest(t, "")
			dir := filepath.Dir(ng.Bin)
			if _, err := c.NginxSet(ng); err != nil {
				t.Fatal(err)
			}
			if out := nginxExec(t, c, "start"); out["ok"] != true {
				t.Fatalf("start: %+v", out)
			}
			pid := runningProxy(t, c)
			wantWatch(t, c, idle)
			tc.end(t, c, pid)
			waitFor(t, func() bool { return c.nginxForeground(c.nginxCfg().Resolved()) == nil }, "the Agent to see it end")

			ng.AutoRestart = true
			if out, err := c.NginxSet(ng); err != nil || out["running"] != false {
				t.Fatalf("switched on: %+v %v", out, err)
			}
			wantWatch(t, c, idle)
			c.nginxWatchStep()
			// Nor after the Agent or the machine restarted.
			next := nextAgent(t, c)
			next.nginxWatchStep()
			if proxyRuns(dir) != 1 {
				t.Fatal("switching the watch on started a proxy that was down")
			}
			wantWatch(t, next, idle)

			pid = startProxy(t, next)
			wantWatch(t, next, map[string]any{"armed": true, "manual_stop": false, "restarts": 0})
			killProxy(t, pid)
			next.nginxWatchStep()
			runningProxy(t, next)
			wantWatch(t, next, map[string]any{"armed": true, "restarts": 1})
		})
	}
}

// A proxy this Agent started runs, even if its state cannot be read.
func TestNginxWatchSwitchedOnTakesOverOneItCannotSee(t *testing.T) {
	setNginxStartSettle(t, 500*time.Millisecond)
	c := testConnector(t, nil)
	ng := testCrest(t, "no-status")
	dir := filepath.Dir(ng.Bin)
	if _, err := c.NginxSet(ng); err != nil {
		t.Fatal(err)
	}
	if out := nginxExec(t, c, "start"); out["ok"] != true {
		t.Fatalf("start: %+v", out)
	}
	waitFor(t, func() bool { return readPID(filepath.Join(dir, "crest.pid")) > 0 }, "the proxy to run")
	ng.AutoRestart = true
	if out, err := c.NginxSet(ng); err != nil || out["running"] != false {
		t.Fatalf("switched on: %+v %v", out, err)
	}
	wantWatch(t, c, map[string]any{"armed": true, "manual_stop": false})
	c.nginxWatchStep()
	if proxyRuns(dir) != 1 {
		t.Fatal("started a second one beside the one running")
	}
}

// The status is read while a start waits, or a large package is unpacked.
func TestNginxGetDoesNotWaitForOperations(t *testing.T) {
	c, _ := watchedCrest(t)
	c.nginxOpMu.Lock()
	defer c.nginxOpMu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := c.NginxGet(); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("NginxGet waited for the operation under way")
	}
}

func TestNginxWatchRunsUntilStopped(t *testing.T) {
	c, dir := watchedCrest(t)
	old := nginxWatchInterval
	nginxWatchInterval = 20 * time.Millisecond
	defer func() { nginxWatchInterval = old }()
	first := startProxy(t, c)
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() { c.RunNginxWatch(stop); close(ended) }()
	killProxy(t, first)
	waitFor(t, func() bool { return proxyRuns(dir) == 2 }, "the proxy to be started again")
	close(stop)
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the watch did not end")
	}
	if pid := runningProxy(t, c); pid == first {
		t.Fatal("not a new process")
	}
}

func TestNginxInstallKeepsAutoRestart(t *testing.T) {
	c := testConnector(t, nil)
	dir := filepath.Join(t.TempDir(), "crest")
	p := installPayload(dir, "crest", false, false)
	p.AutoRestart = true
	out, err := c.NginxPutFile(p, webTestUpload([]byte("#!/bin/sh\nexit 1\n")))
	if err != nil {
		t.Fatal(err)
	}
	if !out["config"].(NginxConfig).AutoRestart || !c.nginxCfg().AutoRestart || out["watch_armed"] != false {
		t.Fatalf("install: %+v", out)
	}
	// The locks are free again, also after an install that failed.
	p.Path, p.Extract = filepath.Join(t.TempDir(), "other"), true
	if _, err := c.NginxPutFile(p, webTestUpload(zipOf(t, map[string]string{"readme.txt": "no program"}, nil))); err == nil {
		t.Fatal("installed a package without the program")
	}
	if _, err := c.NginxPutFile(proto.PutFilePayload{Dest: "bin", Path: "crest", FileID: p.FileID, TransferID: "test"}, webTestUpload([]byte("new"))); err != nil {
		t.Fatal(err)
	}
	if !c.nginxOpMu.TryLock() {
		t.Fatal("still locked")
	}
	c.nginxOpMu.Unlock()
}

func TestNginxWatchErrorIsShortAndWithoutTokens(t *testing.T) {
	got := nginxWatchError(errors.New("console http://127.0.0.1:8899/ui?token=s3cret&x=1\n" + strings.Repeat("错", 600)))
	if strings.Contains(got, "s3cret") || !strings.Contains(got, "/ui?token=***&x=1") || len([]rune(got)) != nginxWatchErrorLimit {
		t.Fatalf("%d characters: %.80s", len([]rune(got)), got)
	}
}
