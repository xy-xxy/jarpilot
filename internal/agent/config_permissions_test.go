package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"jarpilot/internal/proto"
)

func TestSensitiveConfigPermissions(t *testing.T) {
	for _, tt := range []struct {
		name    string
		initial string
		use     func(string) error
	}{
		{"load agent", "token: old-secret\n", func(path string) error {
			cfg, err := LoadAgentConfig(path)
			if err == nil && cfg.Token != "old-secret" {
				t.Errorf("agent token was changed")
			}
			return err
		}},
		{"save agent", "token: old-secret\n", func(path string) error {
			return SaveAgentConfig(path, &AgentConfig{Token: "new-secret"})
		}},
		{"default existing", "token: old-secret\n", func(path string) error {
			if err := WriteDefaultConfig(path); err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err == nil && string(data) != "token: old-secret\n" {
				t.Errorf("default config replaced existing contents: %q", data)
			}
			return err
		}},
		{"load service", "name: app\nexec: [echo, hello]\nenv: {PASSWORD: secret}\n", func(path string) error {
			_, err := LoadServiceSpec(path)
			return err
		}},
		{"save service", "name: app\nexec: [echo, hello]\n", func(path string) error {
			return SaveServiceSpec(path, &ServiceSpec{Name: "app", Exec: []string{"echo", "hello"}, Env: map[string]string{"PASSWORD": "secret"}})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.initial), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := tt.use(path); err != nil {
				t.Fatal(err)
			}
			assertPrivateConfig(t, path)
		})
	}
}

func TestDatabaseConfigPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dbconns.yaml")
	data := "- name: cache\n  type: redis\n  host: localhost\n  port: 6379\n  password: old-secret\n"
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewDBManager(dir)
	conn, ok := m.get("cache")
	if !ok || conn.Password != "old-secret" {
		t.Fatalf("database credentials were not restored")
	}
	assertPrivateConfig(t, path)
	// Exercise saving independently from the permission migration during load.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(proto.DBConn{Name: "cache", Type: "redis", Host: "localhost", Port: 6380}); err != nil {
		t.Fatal(err)
	}
	assertPrivateConfig(t, path)
	reloaded, ok := NewDBManager(dir).get("cache")
	if !ok || reloaded.Port != 6380 || reloaded.Password != "old-secret" {
		t.Fatal("database save lost the update or existing password")
	}
}

func assertPrivateConfig(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("file mode = %04o, want 0600", got)
	}
}
