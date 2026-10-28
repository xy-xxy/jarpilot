package agent

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func availableStartupAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func TestAgentConfigRejectsInvalidConnectionSettings(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"misspelled control port", "control_lisen: 127.0.0.1:7720\n", "control_lisen"},
		{"missing token", "control_listen: 127.0.0.1:7720\n", "token"},
		{"invalid control port", "token: secret\ncontrol_listen: 127.0.0.1:99999\n", "control_listen"},
		{"WS control needs token", "control_ws_listen: 127.0.0.1:7777\n", "token"},
		{"invalid WS port", "token: secret\ncontrol_ws_listen: 127.0.0.1:99999\n", "control_ws_listen"},
		{"invalid WS path", "token: secret\ncontrol_ws_listen: 127.0.0.1:7777\ncontrol_ws_path: /../jarpilot\n", "control_ws_path"},
		{"invalid local API", "listen_addr: 127.0.0.1:bad\n", "listen_addr"},
		{"invalid relay target", "relay_allow: [not-an-address]\n", "relay_allow"},
		{"invalid source allow", "control_allow: [not-an-ip]\n", "control_allow"},
		{"incomplete TLS", "control_tls_cert_file: cert.pem\n", "control_tls"},
		{"invalid server URL", "token: secret\nserver_url: ws://127.0.0.1:bad\n", "server_url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "agent.yaml")
			if err := os.WriteFile(file, []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadAgentConfig(file); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("config error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestAgentStartupFailsWhenControlPortIsOccupied(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	dataDir := t.TempDir()
	config := fmt.Sprintf("listen_addr: %s\ncontrol_listen: %s\ntoken: secret\n", availableStartupAddress(t), occupied.Addr())
	if err := os.WriteFile(filepath.Join(dataDir, "agent.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewProgram(dataDir)
	defer log.SetOutput(os.Stderr)
	if err := p.Start(nil); err == nil || !strings.Contains(err.Error(), "控制监听启动失败") {
		t.Fatalf("startup error = %v", err)
	}
	if p.apiListener != nil || p.ctlListener != nil {
		t.Fatal("failed startup kept a listener open")
	}
}

func TestAgentStartupFailsWhenLocalAPIPortIsOccupied(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	dataDir := t.TempDir()
	config := fmt.Sprintf("listen_addr: %s\n", occupied.Addr())
	if err := os.WriteFile(filepath.Join(dataDir, "agent.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewProgram(dataDir)
	if err := p.Start(nil); err == nil || !strings.Contains(err.Error(), "本地 API 监听失败") {
		t.Fatalf("startup error = %v", err)
	}
	if p.apiListener != nil {
		t.Fatal("failed startup kept the local API listener open")
	}
}

func TestAgentSetupBindsBothListenersBeforeSuccess(t *testing.T) {
	dataDir := t.TempDir()
	config := fmt.Sprintf("listen_addr: %s\ncontrol_listen: %s\ntoken: secret\n", availableStartupAddress(t), availableStartupAddress(t))
	if err := os.WriteFile(filepath.Join(dataDir, "agent.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewProgram(dataDir)
	defer log.SetOutput(os.Stderr)
	if err := p.setup(); err != nil {
		t.Fatal(err)
	}
	defer p.Stop(nil)
	for _, ln := range []net.Listener{p.apiListener, p.ctlListener} {
		if ln == nil {
			t.Fatal("startup reported success without a listener")
		}
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("prebound listener %s unavailable: %v", ln.Addr(), err)
		}
		_ = conn.Close()
	}
}
