//go:build !windows

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestServiceLogExplainsWhyAProcessEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		mode    os.FileMode
		want    []string
	}{
		"not executable": {"#!/bin/sh\nexit 0\n", 0o600, []string{"启动失败", "permission denied", "chmod +x", "后重试"}},
		"wrong format":   {"\x00\x01\x02 not a program", 0o755, []string{"启动失败", "不匹配"}},
		"exit code":      {"#!/bin/sh\nexit 7\n", 0o755, []string{"exit status 7", "后重试"}},
		"clean exit":     {"#!/bin/sh\nexit 0\n", 0o755, []string{"退出码 0"}},
		"signal":         {"#!/bin/sh\nkill -ILL $$\n", 0o755, []string{"signal: illegal instruction"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newHandoffManager(t)
			program := filepath.Join(t.TempDir(), "program")
			if err := os.WriteFile(program, []byte(tc.content), tc.mode); err != nil {
				t.Fatal(err)
			}
			spec := &ServiceSpec{Name: "svc", Exec: []string{program}, Restart: RestartPolicy{Enabled: true, MaxRetries: 10, BackoffSeconds: 30}}
			if err := m.Add(spec); err != nil {
				t.Fatal(err)
			}
			sup, err := m.Get("svc")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sup.Stop() })
			_ = sup.Start()
			status := waitState(t, sup, StateBackoff, 5*time.Second)
			var text string
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				data, _ := os.ReadFile(m.paths.ServiceLog("svc"))
				if text = string(data); strings.Contains(text, "后重试") {
					break
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Fatalf("log misses %q:\n%s", want, text)
				}
			}
			if status.LastError == "" || !strings.Contains(text, status.LastError) {
				t.Fatalf("status %q and log disagree:\n%s", status.LastError, text)
			}
		})
	}
}

func TestServiceLogRecordsGivingUp(t *testing.T) {
	m := newHandoffManager(t)
	program := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(&ServiceSpec{Name: "svc", Exec: []string{program}}); err != nil {
		t.Fatal(err)
	}
	sup, _ := m.Get("svc")
	_ = sup.Start()
	waitState(t, sup, StateFailed, 5*time.Second)
	time.Sleep(100 * time.Millisecond)
	data, _ := os.ReadFile(m.paths.ServiceLog("svc"))
	if !strings.Contains(string(data), "exit status 3") || !strings.Contains(string(data), "；已停止自动重试") {
		t.Fatalf("log does not record the final failure:\n%s", data)
	}
}

func TestWriteFileKeepsBackupAsPrivateAsTheOriginal(t *testing.T) {
	m := newHandoffManager(t)
	work := t.TempDir()
	if err := m.Add(&ServiceSpec{Name: "svc", Exec: []string{"/bin/sh"}, WorkDir: work}); err != nil {
		t.Fatal(err)
	}
	c, err := NewConnector(&AgentConfig{}, m, m.paths)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ file, oldBackup, want os.FileMode }{
		"private":                 {0o600, 0, 0o600},
		"private, public old bak": {0o600, 0o644, 0o600},
		"public":                  {0o644, 0, 0o644},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(work, "redis.conf")
			_ = os.Remove(path + ".bak")
			if err := os.WriteFile(path, []byte("requirepass old"), tc.file); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tc.file); err != nil {
				t.Fatal(err)
			}
			if tc.oldBackup != 0 {
				if err := os.WriteFile(path+".bak", []byte("a much longer earlier backup"), tc.oldBackup); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := c.WriteFile("svc", proto.WriteFilePayload{Path: "redis.conf", Content: "requirepass new"}); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != tc.file {
				t.Fatalf("file mode %v, %v", info.Mode().Perm(), err)
			}
			backup, err := os.Stat(path + ".bak")
			if err != nil || backup.Mode().Perm() != tc.want {
				t.Fatalf("backup mode %v, want %v (%v)", backup.Mode().Perm(), tc.want, err)
			}
			if data, _ := os.ReadFile(path + ".bak"); string(data) != "requirepass old" {
				t.Fatalf("backup content %q", data)
			}
		})
	}
}
