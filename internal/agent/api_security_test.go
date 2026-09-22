package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newSecurityTestAPI(t *testing.T, token string) (http.Handler, *Manager) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{Token: token}
	mgr := NewManager(cfg, paths)
	return NewAPI(mgr, cfg, paths.Base), mgr
}

func TestLocalAPIRequiresConfiguredToken(t *testing.T) {
	h, _ := newSecurityTestAPI(t, "secret")
	for _, tt := range []struct {
		name   string
		tokens []string
		want   int
	}{
		{"missing", nil, http.StatusUnauthorized},
		{"empty", []string{""}, http.StatusUnauthorized},
		{"wrong", []string{"wrong"}, http.StatusUnauthorized},
		{"duplicate", []string{"secret", "wrong"}, http.StatusUnauthorized},
		{"matching", []string{"secret"}, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7717/api/status", nil)
			r.RemoteAddr = "127.0.0.1:1234"
			for _, token := range tt.tokens {
				r.Header.Add("X-JarPilot-Token", token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Fatalf("status=%d, want %d", w.Code, tt.want)
			}
		})
	}
}

func TestLocalAPIRejectsBrowserRequestsBeforeMutation(t *testing.T) {
	for _, token := range []string{"", "secret"} {
		for _, header := range []string{"Origin", "Referer", "Sec-Fetch-Site"} {
			for _, value := range []string{"", "http://127.0.0.1:7717", "http://evil.example", "same-origin", "none"} {
				t.Run("token="+token+"/"+header+"="+value, func(t *testing.T) {
					h, mgr := newSecurityTestAPI(t, token)
					r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7717/api/services", strings.NewReader(`{"name":"browser","exec":["echo"]}`))
					r.RemoteAddr = "127.0.0.1:1234"
					r.Header.Set("X-JarPilot-Token", token)
					r.Header.Set(header, value)
					w := httptest.NewRecorder()
					h.ServeHTTP(w, r)
					if w.Code != http.StatusForbidden {
						t.Fatalf("status=%d, want 403", w.Code)
					}
					if _, err := mgr.Get("browser"); err == nil {
						t.Fatal("browser request created an executable service")
					}
				})
			}
		}
	}
}

func TestLocalAPIWithoutTokenRequiresLoopbackPeerAndHost(t *testing.T) {
	h, _ := newSecurityTestAPI(t, "")
	for _, tt := range []struct {
		name, remote, host string
		want               int
	}{
		{"IPv4", "127.0.0.1:1234", "127.0.0.1:7717", http.StatusOK},
		{"IPv4 loopback subnet", "127.0.0.2:1234", "127.0.0.2", http.StatusOK},
		{"localhost", "127.0.0.1:1234", "localhost:7717", http.StatusOK},
		{"localhost case", "127.0.0.1:1234", "LOCALHOST", http.StatusOK},
		{"IPv6", "[::1]:1234", "[::1]:7717", http.StatusOK},
		{"IPv6 without port", "[::1]:1234", "[::1]", http.StatusOK},
		{"mapped IPv4", "[::ffff:127.0.0.1]:1234", "127.0.0.1", http.StatusOK},
		{"remote address", "192.0.2.1:1234", "localhost:7717", http.StatusForbidden},
		{"remote IPv6", "[2001:db8::1]:1234", "[::1]:7717", http.StatusForbidden},
		{"invalid remote", "localhost:1234", "localhost", http.StatusForbidden},
		{"missing remote port", "127.0.0.1", "localhost", http.StatusForbidden},
		{"DNS rebinding", "127.0.0.1:1234", "evil.example:7717", http.StatusForbidden},
		{"localhost suffix", "127.0.0.1:1234", "localhost.evil.example", http.StatusForbidden},
		{"remote host", "127.0.0.1:1234", "192.0.2.1:7717", http.StatusForbidden},
		{"empty host", "127.0.0.1:1234", "", http.StatusForbidden},
		{"wildcard host", "127.0.0.1:1234", "0.0.0.0:7717", http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://localhost/api/status", nil)
			r.RemoteAddr, r.Host = tt.remote, tt.host
			// Proxy headers cannot turn an untrusted peer or Host into a local one.
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			r.Header.Set("X-Forwarded-Host", "localhost")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Fatalf("status=%d, want %d", w.Code, tt.want)
			}
		})
	}
}

func TestLocalAPIAllowsAuthenticatedCLIToCreateService(t *testing.T) {
	for _, token := range []string{"", "secret"} {
		h, mgr := newSecurityTestAPI(t, token)
		r := httptest.NewRequest(http.MethodPost, "http://localhost:7717/api/services", strings.NewReader(`{"name":"cli","exec":["echo"]}`))
		r.RemoteAddr = "127.0.0.1:1234"
		if token != "" {
			r.Header.Set("X-JarPilot-Token", token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("token=%q status=%d body=%s", token, w.Code, w.Body)
		}
		if _, err := mgr.Get("cli"); err != nil {
			t.Fatalf("CLI service creation failed: %v", err)
		}
	}
}
