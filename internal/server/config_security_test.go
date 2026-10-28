package server

import (
	"bytes"
	"crypto/tls"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConfigPermissionMigration(t *testing.T) {
	for _, token := range []string{"existing-secret", ""} {
		t.Run("token="+token, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "server.yaml")
			data := "listen_addr: 127.0.0.1:7700\ntoken: " + token + "\nui_password: admin-secret\n"
			if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadOrInitConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Token == "" || token != "" && cfg.Token != token || cfg.UIPassword != "admin-secret" {
				t.Fatal("credentials were not preserved or initialized")
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != 0o600 {
					t.Errorf("server config mode = %04o, want 0600", got)
				}
			}
		})
	}
}

func TestConfigGeneratesAdminPasswordWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yaml")
	cfg, err := LoadOrInitConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.UIPassword) < 32 {
		t.Fatalf("generated admin password is too short: %d", len(cfg.UIPassword))
	}
	reloaded, err := LoadOrInitConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.UIPassword != cfg.UIPassword {
		t.Fatal("generated admin password was not persisted")
	}
}

func TestProgramRejectsIncompleteTLS(t *testing.T) {
	for _, field := range []string{"tls_cert_file", "tls_key_file"} {
		t.Run(field, func(t *testing.T) {
			p := NewProgram(t.TempDir())
			if err := os.WriteFile(p.paths.Config(), []byte("token: secret\n"+field+": missing.pem\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := p.setup(); err == nil {
				t.Fatal("incomplete TLS configuration should fail startup")
			}
		})
	}
}

func TestProgramHTTPTransportLimits(t *testing.T) {
	p := NewProgram(t.TempDir())
	if err := os.WriteFile(p.paths.Config(), []byte("listen_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previousLog := log.Writer()
	t.Cleanup(func() {
		log.SetOutput(previousLog)
		if p.logFile != nil {
			p.logFile.Close()
		}
	})
	if err := p.setup(); err != nil {
		t.Fatal(err)
	}
	if p.httpSrv.TLSConfig == nil || p.httpSrv.TLSConfig.MinVersion < tls.VersionTLS12 {
		t.Error("HTTP TLS permits versions older than TLS 1.2")
	}
	if p.httpSrv.ReadHeaderTimeout <= 0 || p.httpSrv.IdleTimeout <= 0 || p.httpSrv.MaxHeaderBytes > 32<<10 {
		t.Error("HTTP server must bound header and idle connection waits")
	}
}

func TestProgramAllowsPrivateHTTPAndRejectsWeakAdminPassword(t *testing.T) {
	for _, tc := range []struct{ name, config string }{
		{"private network plaintext", "listen_addr: 0.0.0.0:7700\ntoken: tok\nui_password: k7!Qz2$p\n"},
		{"weak network password", "listen_addr: 0.0.0.0:7700\ntoken: tok\nui_password: short\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram(t.TempDir())
			previousLog := log.Writer()
			t.Cleanup(func() {
				log.SetOutput(previousLog)
				if p.logFile != nil {
					_ = p.logFile.Close()
				}
			})
			if err := os.WriteFile(p.paths.Config(), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			err := p.setup()
			if tc.name == "private network plaintext" && err != nil {
				t.Fatalf("private network HTTP should remain configurable: %v", err)
			}
			if tc.name == "weak network password" && err == nil {
				t.Fatal("weak password on non-loopback listener should be rejected")
			}
		})
	}
}

func TestProgramDoesNotLogAgentToken(t *testing.T) {
	var logs bytes.Buffer
	previousLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previousLog) })
	p := &Program{
		cfg:     &Config{Token: "must-not-appear-in-logs", ListenAddr: "127.0.0.1:-1"},
		httpSrv: &http.Server{Addr: "127.0.0.1:-1"},
	}
	p.serve() // An invalid port fails immediately without opening a listener.
	if strings.Contains(logs.String(), p.cfg.Token) {
		t.Fatal("startup log contains agent token")
	}
}
