package server

import (
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestHubOriginPolicy(t *testing.T) {
	origins := []string{"https://console.example.com", "proxy.example.com:8443"}
	hub := NewHub("tok", filepath.Join(t.TempDir(), "nodes.json"), origins)
	other := NewHub("tok", filepath.Join(t.TempDir(), "nodes.json"))
	// 配置切片的后续修改不能改变已经创建的 Hub。
	origins[0] = "https://untrusted.example.com"

	for _, tt := range []struct {
		name   string
		origin string
		want   bool
	}{
		{"agent without origin", "", true},
		{"same host", "http://server.example.com:7700", true},
		{"different port", "http://server.example.com:7701", false},
		{"allowed origin", "https://console.example.com", true},
		{"allowed origin wrong scheme", "http://console.example.com", false},
		{"allowed host", "https://proxy.example.com:8443", true},
		{"untrusted origin", "https://untrusted.example.com", false},
		{"malformed origin", "http://[invalid", false},
		{"opaque origin", "null", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://server.example.com:7700/ws/agent", nil)
			r.Header.Set("Origin", tt.origin)
			if got := hub.upgraderFor().CheckOrigin(r); got != tt.want {
				t.Errorf("CheckOrigin(%q) = %v, want %v", tt.origin, got, tt.want)
			}
			if tt.name == "allowed origin" && other.upgraderFor().CheckOrigin(r) {
				t.Error("origin whitelist leaked into a different Hub")
			}
		})
	}
}

func TestProgramAgentWebSocketOriginAndToken(t *testing.T) {
	p := NewProgram(t.TempDir())
	config := "listen_addr: 127.0.0.1:7700\ntoken: tok\nui_password: a-long-admin-password\nallowed_origins: [https://console.example.com]\n"
	if err := os.WriteFile(p.paths.Config(), []byte(config), 0o600); err != nil {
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
	srv := httptest.NewServer(p.httpSrv.Handler)
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/agent"
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}

	for _, tt := range []struct {
		name   string
		origin string
		token  string
		status int
	}{
		{"agent", "", "tok", http.StatusSwitchingProtocols},
		{"same host", srv.URL, "tok", http.StatusSwitchingProtocols},
		{"configured origin", "https://console.example.com", "tok", http.StatusSwitchingProtocols},
		{"untrusted origin", "https://untrusted.example.com", "tok", http.StatusForbidden},
		{"missing token", "https://console.example.com", "", http.StatusUnauthorized},
		{"wrong token", "https://console.example.com", "wrong", http.StatusUnauthorized},
	} {
		t.Run(tt.name, func(t *testing.T) {
			header := http.Header{}
			if tt.origin != "" {
				header.Set("Origin", tt.origin)
			}
			header.Set("X-JarPilot-Token", tt.token)
			conn, resp, err := dialer.Dial(url, header)
			if conn != nil {
				defer conn.Close()
			}
			if resp == nil {
				t.Fatalf("no handshake response: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.status {
				t.Fatalf("handshake status = %d, want %d (error: %v)", resp.StatusCode, tt.status, err)
			}
			if tt.status == http.StatusSwitchingProtocols && err != nil {
				t.Fatalf("websocket handshake: %v", err)
			}
		})
	}
}
