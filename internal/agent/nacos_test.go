package agent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func nacosArchive(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nacos-server.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for name, contents := range entries {
		entry, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func nacosTarArchive(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nacos-server.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	w := tar.NewWriter(gz)
	for name, contents := range entries {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(contents))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNacosInstallRegistersIsolatedManagedService(t *testing.T) {
	for _, major := range []int{2, 3} {
		t.Run(string(rune('0'+major)), func(t *testing.T) {
			paths := NewPaths(t.TempDir())
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			cfg := &AgentConfig{}
			mgr := NewManager(cfg, paths)
			connector, err := NewConnector(cfg, mgr, paths)
			if err != nil {
				t.Fatal(err)
			}
			entries := map[string]string{
				"nacos/target/nacos-server.jar":     "jar data",
				"nacos/bin/startup.sh":              "#!/bin/bash\nexport MODE=\"cluster\"\nwhile getopts ':m:' opt; do MODE=$OPTARG; done\n",
				"nacos/conf/application.properties": "server.port=8848\nnacos.core.auth.server.identity.key=\n",
				"nacos/conf/nacos-logback.xml":      "<xml/>",
			}
			format, archive := "zip", nacosArchive(t, entries)
			if major == 3 {
				format, archive = "tgz", nacosTarArchive(t, entries)
			}
			p := proto.NacosInstallPayload{Name: "registry", Major: major, Format: format, Port: 9948, MemoryMB: 512, TransferID: "test", AutoStart: true}
			download := func(_, dst, _ string, _ int64, _ string) error {
				data, err := os.ReadFile(archive)
				if err != nil {
					return err
				}
				return os.WriteFile(dst, data, 0o600)
			}
			result, err := connector.NacosInstall(p, download)
			if err != nil {
				t.Fatal(err)
			}
			if result["started"] != false || result["path"] != paths.NacosDir("registry") {
				t.Fatalf("unexpected result: %+v", result)
			}
			sup, err := mgr.Get("registry")
			if err != nil {
				t.Fatal(err)
			}
			spec := sup.Spec()
			if spec.Kind != "nacos" || spec.WorkDir != paths.NacosDir("registry") || spec.JarPath != filepath.Join(spec.WorkDir, "target", "nacos-server.jar") || !spec.AutoStart || spec.HealthCheck.Target != "9948" {
				t.Fatalf("invalid Nacos service: %+v", spec)
			}
			command, err := buildCommand(spec, cfg)
			if err != nil || command.Dir != spec.WorkDir || !strings.Contains(strings.Join(command.Args, " "), "-jar") || strings.Contains(strings.Join(command.Args, " "), "nacos.standalone") {
				t.Fatalf("Nacos is not supervised directly: %v %+v", err, command)
			}
			properties, err := os.ReadFile(filepath.Join(spec.WorkDir, "conf", "application.properties"))
			if err != nil {
				t.Fatal(err)
			}
			if major == 3 && (!strings.Contains(string(properties), "nacos.plugin.auth.nacos.token.secret.key=") || strings.Contains(string(properties), "nacos.core.auth.server.identity.key=\n")) {
				t.Fatal("Nacos 3 authentication settings were not initialized")
			}
			portKey := "server.port=9948"
			if major == 3 {
				portKey = "nacos.server.main.port=9948"
			}
			if !strings.Contains(string(properties), portKey) {
				t.Fatalf("Nacos main port was not configured: %s", properties)
			}
			if _, err := connector.NacosInstall(p, download); err == nil {
				t.Fatal("duplicate Nacos install replaced an existing service")
			}
		})
	}
}

func TestNacosStartupModeFollowsScriptDefault(t *testing.T) {
	home := filepath.Join(t.TempDir(), "nacos")
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := nacosServiceSpec(proto.NacosInstallPayload{Name: "nacos", Major: 3, Port: 8848, MemoryMB: 512}, home)
	script := filepath.Join(home, "bin", "startup.sh")
	for _, tc := range []struct {
		mode           string
		wantStandalone bool
	}{{"cluster", false}, {"standalone", true}, {"cluster", false}} {
		if err := os.WriteFile(script, []byte("#!/bin/bash\nexport MODE=\""+tc.mode+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		command, err := buildCommand(spec, &AgentConfig{})
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Contains(strings.Join(command.Args, " "), "-Dnacos.standalone=true")
		if got != tc.wantStandalone {
			t.Fatalf("script MODE=%s, standalone=%v, command=%v", tc.mode, got, command.Args)
		}
	}
	if err := os.WriteFile(script, []byte("MODE=$OPTARG\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := buildCommand(spec, &AgentConfig{}); err == nil {
		t.Fatal("unrecognized startup MODE was silently guessed")
	}
	if err := os.Remove(script); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "bin", "startup.cmd"), []byte("@echo off\r\nset MODE=\"standalone\"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	command, err := buildCommand(spec, &AgentConfig{})
	if err != nil || !strings.Contains(strings.Join(command.Args, " "), "-Dnacos.standalone=true") {
		t.Fatalf("Windows script fallback failed: %v %+v", err, command)
	}
}

func TestNacosVisualAuthConfiguration(t *testing.T) {
	file := filepath.Join(t.TempDir(), "application.properties")
	if err := os.WriteFile(file, []byte("nacos.core.auth.enabled=false\nnacos.core.auth.server.identity.key=\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))
	p := proto.NacosInstallPayload{Major: 3, AuthConfigured: true, AuthEnabled: true, TokenSecret: secret, IdentityKey: "node-key", IdentityValue: "node-value"}
	if err := configureNacosAuth(file, p); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"nacos.core.auth.enabled=true", "nacos.core.auth.admin.enabled=true", "nacos.core.auth.console.enabled=true", "nacos.core.auth.plugin.nacos.token.secret.key=" + secret, "nacos.plugin.auth.nacos.token.secret.key=" + secret, "nacos.core.auth.server.identity.key=node-key", "nacos.core.auth.server.identity.value=node-value"} {
		if !strings.Contains(string(data), part) {
			t.Fatalf("missing Nacos auth setting %s", part)
		}
	}
	if err := configureNacosAuth(file, proto.NacosInstallPayload{Major: 3, AuthConfigured: true, AuthEnabled: true, TokenSecret: "invalid"}); err == nil {
		t.Fatal("invalid token secret accepted")
	}
}

func TestNacosLegacyStandaloneOptionRemovedOnLoad(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	spec := &ServiceSpec{Name: "nacos-old", Kind: "nacos", JarPath: filepath.Join(paths.Base, "nacos-server.jar"), JvmOpts: []string{"-Xmx512m", "-Dnacos.standalone=true", "-Dnacos.home=/old"}}
	file := paths.ServiceSpec(spec.Name)
	if err := SaveServiceSpec(file, spec); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(&AgentConfig{}, paths)
	if err := mgr.LoadAll(); err != nil {
		t.Fatal(err)
	}
	sup, err := mgr.Get(spec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(sup.Spec().JvmOpts, " ") != "-Xmx512m -Dnacos.home=/old" {
		t.Fatalf("old Nacos option retained: %+v", sup.Spec().JvmOpts)
	}
	data, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(data), "standalone") {
		t.Fatalf("old service file not migrated: %v %s", err, data)
	}
}

func TestNacosInstallRejectsInvalidPackageWithoutService(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	mgr := NewManager(cfg, paths)
	connector, err := NewConnector(cfg, mgr, paths)
	if err != nil {
		t.Fatal(err)
	}
	archive := nacosArchive(t, map[string]string{"nacos/conf/application.properties": "server.port=8848"})
	p := proto.NacosInstallPayload{Name: "invalid", Major: 2, Format: "zip", Port: 8848, MemoryMB: 512, TransferID: "test"}
	_, err = connector.NacosInstall(p, func(_, dst, _ string, _ int64, _ string) error {
		data, err := os.ReadFile(archive)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o600)
	})
	if err == nil || !strings.Contains(err.Error(), "target/nacos-server.jar") {
		t.Fatalf("invalid package was installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.AppsDir(), "invalid")); !os.IsNotExist(err) {
		t.Fatalf("invalid install left service files: %v", err)
	}
}
