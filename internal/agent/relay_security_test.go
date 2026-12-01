package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRelayTargetAllowlist(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rules   []string
		address string
		want    bool
	}{
		{"disabled by default", nil, "10.20.1.5:7720", false},
		{"exact target", []string{"10.20.1.5:7720"}, "10.20.1.5:7720", true},
		{"cidr and port", []string{"10.20.0.0/16:7720"}, "10.20.1.5:7720", true},
		{"wrong port", []string{"10.20.0.0/16:7720"}, "10.20.1.5:22", false},
		{"outside cidr", []string{"10.20.0.0/16:7720"}, "10.21.1.5:7720", false},
		{"hostname exact", []string{"db.internal:5432"}, "db.internal:5432", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := relayTargetAllowed(tc.rules, tc.address); got != tc.want {
				t.Fatalf("relayTargetAllowed(%v, %q)=%v, want %v", tc.rules, tc.address, got, tc.want)
			}
		})
	}
}

func TestServiceConsoleAddressUsesConsolePort(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	mgr := NewManager(cfg, paths)
	c := &Connector{cfg: cfg, mgr: mgr, paths: paths}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	properties := filepath.Join(root, "conf", "application.properties")
	if err := os.WriteFile(properties, []byte("nacos.server.main.port=8848\nnacos.console.port=18080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr.sups["n3"] = NewSupervisor(&ServiceSpec{Name: "n3", Kind: "nacos", NacosMajor: 3, WorkDir: root}, cfg, paths)
	mgr.sups["n2"] = NewSupervisor(&ServiceSpec{Name: "n2", Kind: "nacos", NacosMajor: 2, HealthCheck: &HealthCheck{Target: "8849"}}, cfg, paths)
	mgr.sups["files"] = NewSupervisor(&ServiceSpec{Name: "files", Kind: "minio", Exec: []string{"minio", "server", "--console-address", "0.0.0.0:9001"}}, cfg, paths)
	mgr.sups["rustfs"] = NewSupervisor(&ServiceSpec{Name: "rustfs", Kind: "rustfs", Exec: []string{"rustfs", "server"}}, cfg, paths)
	mgr.sups["rustfs-health"] = NewSupervisor(&ServiceSpec{Name: "rustfs-health", Kind: "rustfs", Exec: []string{"rustfs", "server"}, HealthCheck: &HealthCheck{Type: "tcp", Target: "19001"}}, cfg, paths)
	mgr.sups["rustfs-api-health"] = NewSupervisor(&ServiceSpec{Name: "rustfs-api-health", Kind: "rustfs", Exec: []string{"rustfs", "server"}, HealthCheck: &HealthCheck{Type: "tcp", Target: "9000"}}, cfg, paths)
	mgr.sups["rustfs-custom-api"] = NewSupervisor(&ServiceSpec{Name: "rustfs-custom-api", Kind: "rustfs", Exec: []string{"rustfs", "server", "--address", ":19001"}, HealthCheck: &HealthCheck{Type: "tcp", Target: "19001"}}, cfg, paths)
	mgr.sups["rustfs-conflict"] = NewSupervisor(&ServiceSpec{Name: "rustfs-conflict", Kind: "rustfs", Exec: []string{"rustfs", "server", "--address", ":9001"}, HealthCheck: &HealthCheck{Type: "tcp", Target: "9001"}}, cfg, paths)
	mgr.sups["rustfs-env"] = NewSupervisor(&ServiceSpec{Name: "rustfs-env", Kind: "rustfs", Exec: []string{"rustfs", "server"}, Env: map[string]string{"RUSTFS_CONSOLE_ADDRESS": ":9011"}}, cfg, paths)
	mgr.sups["rustfs-flag"] = NewSupervisor(&ServiceSpec{Name: "rustfs-flag", Kind: "rustfs", Exec: []string{"rustfs", "server", "--console-address=:9013", "--console-enable", "true"}, Env: map[string]string{"RUSTFS_CONSOLE_ADDRESS": ":9011", "RUSTFS_CONSOLE_ENABLE": "false"}}, cfg, paths)
	// --console-enable takes no value: the "false" after it is a data
	// directory to RustFS, and the console stays on.
	mgr.sups["rustfs-flag-word"] = NewSupervisor(&ServiceSpec{Name: "rustfs-flag-word", Kind: "rustfs", Exec: []string{"rustfs", "server", "--console-enable", "false", "--console-address", ":9014"}}, cfg, paths)
	mgr.sups["redis"] = NewSupervisor(&ServiceSpec{Name: "redis", Kind: "redis"}, cfg, paths)
	for _, tc := range []struct{ name, want string }{{"n3", "127.0.0.1:18080"}, {"n2", "127.0.0.1:8849"}, {"files", "127.0.0.1:9001"}, {"rustfs", "127.0.0.1:9001"}, {"rustfs-health", "127.0.0.1:19001"}, {"rustfs-api-health", "127.0.0.1:9001"}, {"rustfs-custom-api", "127.0.0.1:9001"}, {"rustfs-env", "127.0.0.1:9011"}, {"rustfs-flag", "127.0.0.1:9013"}, {"rustfs-flag-word", "127.0.0.1:9014"}} {
		got, err := c.serviceConsoleAddress(tc.name)
		if err != nil || got != tc.want {
			t.Fatalf("%s: %q, %v; want %s", tc.name, got, err, tc.want)
		}
	}
	if _, err := c.serviceConsoleAddress("redis"); err == nil {
		t.Fatal("Redis must not expose a Web console relay")
	}
	if _, err := c.serviceConsoleAddress("rustfs-conflict"); err == nil {
		t.Fatal("RustFS console was guessed on its S3 API port")
	}
	mgr.sups["minio-default"] = NewSupervisor(&ServiceSpec{Name: "minio-default", Kind: "minio", Exec: []string{"minio", "server"}}, cfg, paths)
	if _, err := c.serviceConsoleAddress("minio-default"); err == nil {
		t.Fatal("MinIO console port must not be guessed")
	}
	mgr.sups["rustfs-disabled"] = NewSupervisor(&ServiceSpec{Name: "rustfs-disabled", Kind: "rustfs", Exec: []string{"rustfs", "server", "--console-enable=false"}}, cfg, paths)
	if _, err := c.serviceConsoleAddress("rustfs-disabled"); err == nil {
		t.Fatal("disabled RustFS console was accepted")
	}
	if _, err := writeMachineEnv(paths, map[string]string{"RUSTFS_CONSOLE_ADDRESS": ":9012"}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.serviceConsoleAddress("rustfs"); err != nil || got != "127.0.0.1:9012" {
		t.Fatalf("machine console address: %q %v", got, err)
	}
	mgr.sups["foreign"] = NewSupervisor(&ServiceSpec{Name: "foreign", Kind: "minio", Exec: []string{"minio", "server", "--console-address", "192.0.2.9:9001"}}, cfg, paths)
	if _, err := c.serviceConsoleAddress("foreign"); err == nil {
		t.Fatal("console relay accepted a non-local address")
	}
	if err := os.WriteFile(properties, []byte("nacos.console.port=bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.serviceConsoleAddress("n3"); err == nil {
		t.Fatal("invalid Nacos console port was accepted")
	}
}

func TestCrestConsoleTargetRequiresLocalManagementURL(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want string
	}{
		{"http://127.0.0.1:8899/ui?token=test-secret", "127.0.0.1:8899"},
		{"http://localhost:8899/ui?token=test-secret", "127.0.0.1:8899"},
		{"http://[::1]:8899/ui?token=test-secret", "[::1]:8899"},
		{"http://192.0.2.8:8899/ui?token=test-secret", ""},
		{"http://127.0.0.1:8899/", ""},
		{"http://127.0.0.1:8899/ui", ""},
		{"http://127.0.0.1:0/ui?token=test-secret", ""},
		{"", ""},
	} {
		got, path, err := crestConsoleTarget(tc.url)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatalf("url=%q: %q, %v; want %q", tc.url, got, err, tc.want)
		}
		if tc.want != "" && path != "/ui?token=test-secret" {
			t.Fatalf("lost URL path and token: %q", path)
		}
	}
}

func TestCrestConsoleUsesConfiguredRunningProxy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a shell fixture")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "crest")
	conf := filepath.Join(root, "crest.yml")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'pid=123 listening=127.0.0.1:18080'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte("listen: ':18080'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Connector{cfg: &AgentConfig{Nginx: &NginxConfig{Type: "crest", Bin: bin, ConfFile: conf, ConsoleURL: "http://127.0.0.1:19090/ui?token=test-secret"}}}
	got, err := c.serviceConsoleAddress("@crest")
	if err != nil || got != "127.0.0.1:19090" {
		t.Fatalf("address %q, %v", got, err)
	}
	info, err := c.NginxGet()
	if err != nil || info["console_configured"] != true || info["config"].(NginxConfig).ConsoleURL != "" || info["raw"].(NginxConfig).ConsoleURL != "" {
		t.Fatalf("management token leaked in general API: %+v, %v", info, err)
	}
	c.cfg.Nginx.Type = "nginx"
	if _, err := c.serviceConsoleAddress("@crest"); err == nil {
		t.Fatal("non-Crest proxy was accepted")
	}
}

func TestCrestConsoleConfigPersistsAndRejectsRemoteTarget(t *testing.T) {
	c := testConnector(t, nil)
	if _, err := c.NginxSet(NginxConfig{Type: "crest", ConsoleURL: "http://192.0.2.9:19090/ui?token=test-secret"}); err == nil {
		t.Fatal("remote control target accepted")
	}
	if _, err := c.NginxSet(NginxConfig{Type: "crest", ConsoleURL: "http://127.0.0.1:19090/ui?token=test-secret"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadAgentConfig(c.paths.AgentConfig())
	if err != nil || loaded.Nginx == nil || loaded.Nginx.ConsoleURL != "http://127.0.0.1:19090/ui?token=test-secret" {
		t.Fatalf("saved config: %+v, %v", loaded, err)
	}
	if _, err := c.NginxSet(NginxConfig{Type: "crest"}); err != nil {
		t.Fatal(err)
	}
	if c.cfg.Nginx.ConsoleURL == "" {
		t.Fatal("empty form erased saved URL")
	}
	if _, err := c.NginxSet(NginxConfig{Type: "crest", ClearConsoleURL: true}); err != nil {
		t.Fatal(err)
	}
	if c.cfg.Nginx.ConsoleURL != "" {
		t.Fatal("clear did not remove URL")
	}
}
