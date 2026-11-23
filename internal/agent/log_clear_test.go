package agent

import (
	"encoding/json"
	"jarpilot/internal/logfile"
	"os"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func writeLogClearFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertLogClearContent(t *testing.T, path, content string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != content {
		t.Fatalf("%s = %q, error=%v; want %q", path, data, err, content)
	}
}

func TestTruncateLogPreservesOpenAppendDescriptor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("before\n"); err != nil {
		t.Fatal(err)
	}
	before, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := logfile.Truncate(dir, "app.log"); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || after.Size() != 0 {
		t.Fatal("clear replaced or failed to truncate the open log")
	}
	if _, err := f.WriteString("after\n"); err != nil {
		t.Fatal(err)
	}
	assertLogClearContent(t, path, "after\n")
	if err := logfile.Truncate(dir, "missing/log.log"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Fatal("clear created a missing log or parent directory")
	}
}

func TestClearServiceLogSelectionAndJarProtection(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	current := c.paths.ServiceLog(spec.Name)
	previous := current + ".1"
	writeLogClearFixture(t, current, "current")
	writeLogClearFixture(t, previous, "previous")
	if err := c.ClearLogs(spec.Name, proto.LogsPayload{Prev: true}); err != nil {
		t.Fatal(err)
	}
	assertLogClearContent(t, current, "current")
	assertLogClearContent(t, previous, "")
	for _, name := range []string{"logs/app.log", "console.out", "console.err.1", "app.LOG.2026-09-22"} {
		path := filepath.Join(filepath.Dir(spec.JarPath), filepath.FromSlash(name))
		writeLogClearFixture(t, path, "custom")
		if err := c.ClearLogs(spec.Name, proto.LogsPayload{File: name}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		assertLogClearContent(t, path, "")
	}
	for _, name := range []string{"app.jar", "config.yml", "config.json", "settings.properties", "app.log.jar", "app.log.yaml", "app.log.properties", "app.out.xml", "app.err.json", "app.log.exe", "../outside.log", `/absolute.log`, `C:outside.log`, `a.log:stream`} {
		if err := c.ClearLogs(spec.Name, proto.LogsPayload{File: name}); err == nil {
			t.Errorf("accepted non-log or invalid path %q", name)
		}
	}
	if err := c.ClearLogs("../app", proto.LogsPayload{}); err == nil {
		t.Fatal("accepted unknown/traversing service")
	}
	assertLogClearContent(t, spec.JarPath, "jar")
	t.Run("hardlink to active jar", func(t *testing.T) {
		alias := filepath.Join(filepath.Dir(spec.JarPath), "alias.log")
		if err := os.Link(spec.JarPath, alias); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if err := c.ClearLogs(spec.Name, proto.LogsPayload{File: "alias.log"}); err == nil {
			t.Fatal("cleared an alias of the active jar")
		}
		assertLogClearContent(t, spec.JarPath, "jar")
	})
}

func TestClearLogRejectsSymlinksAndDirectories(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.log")
	writeLogClearFixture(t, secret, "outside")
	inside := filepath.Join(dir, "inside.log")
	writeLogClearFixture(t, inside, "inside")
	makePathTestSymlink(t, secret, filepath.Join(dir, "outside.log"))
	makePathTestSymlink(t, inside, filepath.Join(dir, "linked.log"))
	makePathTestSymlink(t, outside, filepath.Join(dir, "escape"))
	if err := os.Mkdir(filepath.Join(dir, "directory.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"outside.log", "linked.log", "escape/secret.log", "directory.log"} {
		if err := logfile.Truncate(dir, name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	assertLogClearContent(t, secret, "outside")
	assertLogClearContent(t, inside, "inside")
}

func TestClearLogRejectsHardLinkedConfigWithoutRestrictingReads(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	dir := filepath.Dir(spec.JarPath)
	config := filepath.Join(dir, "application.yaml")
	writeLogClearFixture(t, config, "configuration\n")
	if err := os.Link(config, filepath.Join(dir, "alias.log")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	path, err := logfile.Resolve(dir, "alias.log")
	if err != nil {
		t.Fatalf("hard-link restriction affected reads: %v", err)
	}
	if lines, err := logfile.ReadLastLines(path, 10); err != nil || len(lines) != 1 || lines[0] != "configuration" {
		t.Fatalf("hard-linked log read failed: %v %v", lines, err)
	}
	if err := c.ClearLogs(spec.Name, proto.LogsPayload{File: "alias.log"}); err == nil {
		t.Fatal("cleared a hard-linked configuration alias")
	}
	assertLogClearContent(t, config, "configuration\n")
}

func TestAgentAndNginxLogClearActions(t *testing.T) {
	c := testConnector(t, testSpec(t))
	for _, file := range []string{"agent.log", "agent-upgrade.log"} {
		for _, prev := range []bool{false, true} {
			name := file
			if prev {
				name += ".1"
			}
			path := filepath.Join(c.paths.LogsDir(), name)
			writeLogClearFixture(t, path, "system\n")
			payload, _ := json.Marshal(proto.LogsPayload{File: file, Prev: prev})
			data, err := c.handle(&proto.Message{Action: proto.ActionAgentLog, Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			var response struct {
				Lines []string `json:"lines"`
			}
			if err := json.Unmarshal(data, &response); err != nil || len(response.Lines) != 1 || response.Lines[0] != "system" {
				t.Fatalf("unexpected system log: %s %v", data, err)
			}
			if _, err := c.handle(&proto.Message{Action: proto.ActionAgentLogClear, Payload: payload}); err != nil {
				t.Fatal(err)
			}
			assertLogClearContent(t, path, "")
		}
	}
	for _, file := range []string{"agent.yaml", "../agent.log", "server.log", "agent.log.1"} {
		if err := c.ClearAgentLog(proto.LogsPayload{File: file}); err == nil {
			t.Errorf("accepted system log filename %q", file)
		}
	}
	root := t.TempDir()
	c.cfg.Nginx = &NginxConfig{Prefix: root, Bin: filepath.Join(root, "nginx")}
	path := filepath.Join(root, "logs", "access.log")
	writeLogClearFixture(t, path, "access")
	if _, err := c.handle(&proto.Message{Action: proto.ActionNginxLogClear, Payload: json.RawMessage(`{"file":"access.log"}`)}); err != nil {
		t.Fatal(err)
	}
	assertLogClearContent(t, path, "")
	for _, file := range []string{"", "nginx.pid", "../nginx.conf", "nginx.conf", "sub/access.log"} {
		if err := c.ClearNginxLog(proto.LogsPayload{File: file}); err == nil {
			t.Errorf("accepted nginx non-log %q", file)
		}
	}
	for _, action := range []string{proto.ActionClearLogs, proto.ActionAgentLogClear, proto.ActionNginxLogClear} {
		if _, err := c.handle(&proto.Message{Action: action, Name: "app", Payload: json.RawMessage(`{"prev":`)}); err == nil {
			t.Errorf("ignored malformed %s payload", action)
		}
	}
}
