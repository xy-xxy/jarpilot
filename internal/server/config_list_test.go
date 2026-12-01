package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// List settings are read as lists, one item per line after "- "; an origin
// copied with a trailing "/" still matches.
func TestListSettingsAreLists(t *testing.T) {
	for _, tc := range []struct {
		yaml                    string
		origins, proxies, dials []string
	}{
		{yaml: "allowed_origins:\n  - http://203.0.113.7:9040", origins: []string{"http://203.0.113.7:9040"}},
		{yaml: "allowed_origins:\n  - http://a:1/\n  - https://b", origins: []string{"http://a:1", "https://b"}},
		{yaml: "allowed_origins: [https://console.example.com]", origins: []string{"https://console.example.com"}},
		{yaml: "allowed_origins:"},
		{yaml: "trusted_proxies:\n  - 10.0.0.1\ndial_agents:\n  - 10.0.0.2:7701", proxies: []string{"10.0.0.1"}, dials: []string{"10.0.0.2:7701"}},
	} {
		path := filepath.Join(t.TempDir(), "server.yaml")
		if err := os.WriteFile(path, []byte("listen_addr: 127.0.0.1:7700\ntoken: tok\n"+tc.yaml+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadOrInitConfig(path)
		if err != nil {
			t.Fatalf("%q: %v", tc.yaml, err)
		}
		if !reflect.DeepEqual([]string(cfg.AllowedOrigins), tc.origins) || !reflect.DeepEqual([]string(cfg.TrustedProxies), tc.proxies) || !reflect.DeepEqual([]string(cfg.DialAgents), tc.dials) {
			t.Fatalf("%q: origins %q proxies %q dials %q", tc.yaml, cfg.AllowedOrigins, cfg.TrustedProxies, cfg.DialAgents)
		}
		// Saved back (as when passwords move to users.json), it reads the same.
		if err := saveServerConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		again, err := LoadOrInitConfig(path)
		if err != nil || !reflect.DeepEqual(again, cfg) {
			t.Fatalf("%q: saved config reads back as %+v (%v)", tc.yaml, again, err)
		}
	}
}

// Written on one line, a list setting is refused with the line and the form
// to use, not yaml's "cannot unmarshal !!str into []string".
func TestOneLineListSettingNamesTheFix(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"allowed_origins: http://203.0.113.7:9040", "第 3 行的 http://203.0.113.7:9040 要写成列表：冒号后换行，下一行写“  - http://203.0.113.7:9040”"},
		{"trusted_proxies: 10.0.0.1", "第 3 行的 10.0.0.1 要写成列表"},
	} {
		path := filepath.Join(t.TempDir(), "server.yaml")
		if err := os.WriteFile(path, []byte("listen_addr: 127.0.0.1:7700\ntoken: tok\n"+tc.yaml+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadOrInitConfig(path)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "unmarshal") {
			t.Fatalf("%q: %v", tc.yaml, err)
		}
	}
}

// With allowed_origins listed, a login through the forwarded address passes
// the cross-site check, even when the entry ends in "/".
func TestServerStartsWithAllowedOrigins(t *testing.T) {
	p := NewProgram(t.TempDir())
	config := "listen_addr: 127.0.0.1:7700\ntoken: tok\nui_password: a-long-admin-password\nallowed_origins:\n  - http://203.0.113.7:9040/\n"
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
	login := func(origin string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"username": "admin", "password": "a-long-admin-password"})
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/login", bytes.NewReader(body))
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		p.httpSrv.Handler.ServeHTTP(w, r)
		return w
	}
	if w := login("http://203.0.113.7:9040"); w.Code != http.StatusOK {
		t.Fatalf("login through the forwarded address: %d %s", w.Code, w.Body.String())
	}
	if w := login("http://198.51.100.9:9040"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "拒绝跨站请求") {
		t.Fatalf("other address let in: %d %s", w.Code, w.Body.String())
	}
}

// An entry that can never match is named in server.log; the Server still starts.
func TestUnusableAllowedOriginIsLogged(t *testing.T) {
	p := NewProgram(t.TempDir())
	config := "listen_addr: 127.0.0.1:7700\ntoken: tok\nui_password: a-long-admin-password\nallowed_origins:\n  - http://203.0.113.7:9040/jarpilot\n"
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
	data, _ := os.ReadFile(p.paths.ServerLog())
	if !strings.Contains(string(data), `"http://203.0.113.7:9040/jarpilot" 无法使用`) {
		t.Fatalf("server.log does not name the unusable entry:\n%s", data)
	}
}

// Run as a system service, the reason the Server did not start is written to
// server.log, where it can be found.
func TestStartFailureIsWrittenToServerLog(t *testing.T) {
	p := NewProgram(t.TempDir())
	if err := os.MkdirAll(p.paths.LogsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "listen_addr: 127.0.0.1:7700\ntoken: tok\nallowed_origins: http://203.0.113.7:9040\n"
	if err := os.WriteFile(p.paths.Config(), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(nil); err == nil {
		t.Fatal("started with allowed_origins on one line")
	}
	data, _ := os.ReadFile(p.paths.ServerLog())
	if !strings.Contains(string(data), "控制端启动失败") || !strings.Contains(string(data), "要写成列表") {
		t.Fatalf("server.log does not say why:\n%s", data)
	}
}
