package server

import (
	"bytes"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestMutationOriginPolicy(t *testing.T) {
	for _, tt := range []struct {
		name    string
		headers http.Header
		allowed []string
		tls     bool
		want    bool
	}{
		{name: "command line", want: true},
		{name: "same origin", headers: http.Header{"Origin": {"http://server.example.com"}}, want: true},
		{name: "explicit default port", headers: http.Header{"Origin": {"http://SERVER.example.com:80"}}, want: true},
		{name: "TLS same origin", tls: true, headers: http.Header{"Origin": {"https://server.example.com:443"}}, want: true},
		{name: "wrong scheme", headers: http.Header{"Origin": {"https://server.example.com"}}},
		{name: "wrong port", headers: http.Header{"Origin": {"http://server.example.com:7700"}}},
		{name: "cross origin", headers: http.Header{"Origin": {"https://evil.example"}}},
		{name: "opaque origin", headers: http.Header{"Origin": {"null"}}},
		{name: "empty origin", headers: http.Header{"Origin": {""}}},
		{name: "multiple origins", headers: http.Header{"Origin": {"http://server.example.com", "https://evil.example"}}},
		{name: "origin with credentials", headers: http.Header{"Origin": {"http://user@server.example.com"}}},
		{name: "origin with path", headers: http.Header{"Origin": {"http://server.example.com/"}}},
		{name: "origin with query", headers: http.Header{"Origin": {"http://server.example.com?"}}},
		{name: "origin with fragment", headers: http.Header{"Origin": {"http://server.example.com#x"}}},
		{name: "whitelisted origin", headers: http.Header{"Origin": {"https://console.example"}}, allowed: []string{"https://console.example"}, want: true},
		{name: "legacy host whitelist", headers: http.Header{"Origin": {"https://console.example:8443"}}, allowed: []string{"console.example:8443"}, want: true},
		{name: "same origin referer", headers: http.Header{"Referer": {"http://server.example.com/panel?q=1#tab"}}, want: true},
		{name: "cross origin referer", headers: http.Header{"Referer": {"https://evil.example/panel"}}},
		{name: "relative referer", headers: http.Header{"Referer": {"/panel"}}},
		{name: "credential referer", headers: http.Header{"Referer": {"http://user@server.example.com/panel"}}},
		{name: "multiple referers", headers: http.Header{"Referer": {"http://server.example.com/a", "http://server.example.com/b"}}},
		{name: "origin takes precedence", headers: http.Header{"Origin": {"https://evil.example"}, "Referer": {"http://server.example.com/"}}},
		{name: "fetch same origin", headers: http.Header{"Sec-Fetch-Site": {"same-origin"}}, want: true},
		{name: "fetch none", headers: http.Header{"Sec-Fetch-Site": {"none"}}, want: true},
		{name: "fetch same site", headers: http.Header{"Sec-Fetch-Site": {"same-site"}}},
		{name: "fetch cross site", headers: http.Header{"Sec-Fetch-Site": {"cross-site"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &apiServer{cfg: &Config{UIPassword: "admin", AllowedOrigins: tt.allowed}, audit: NewAuditor(filepath.Join(t.TempDir(), "audit.log"))}
			called := false
			h := a.auth(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			})
			r := httptest.NewRequest(http.MethodPost, "http://server.example.com/api/change", strings.NewReader("{}"))
			if tt.headers != nil {
				r.Header = tt.headers.Clone()
			}
			r.SetBasicAuth("admin", "admin")
			if tt.tls {
				r.TLS = &tls.ConnectionState{}
			}
			w := httptest.NewRecorder()
			h(w, r)
			wantStatus := http.StatusForbidden
			if tt.want {
				wantStatus = http.StatusNoContent
			}
			if called != tt.want || w.Code != wantStatus {
				t.Fatalf("called=%v status=%d, want called=%v status=%d", called, w.Code, tt.want, wantStatus)
			}
		})
	}
}

func TestRequestBodyLimitsBeforeMutation(t *testing.T) {
	for _, tt := range []struct {
		name          string
		path          string
		body          string
		contentLength int64
		want          int
	}{
		{"at limit", "/api/change", strings.Repeat(" ", maxRequestBodySize), maxRequestBodySize, http.StatusNoContent},
		{"declared oversized", "/api/change", "{}", maxRequestBodySize + 1, http.StatusRequestEntityTooLarge},
		{"chunked oversized trailing data", "/api/change", "{}" + strings.Repeat(" ", maxRequestBodySize), -1, http.StatusRequestEntityTooLarge},
		{"incorrect short content length", "/api/change", strings.Repeat(" ", maxRequestBodySize+1), 2, http.StatusRequestEntityTooLarge},
		{"upload uses larger limit", "/api/nodes/n/services/app/file", strings.Repeat(" ", maxRequestBodySize+1), maxRequestBodySize + 1, http.StatusNoContent},
		{"oversized upload", "/api/nodes/n/services/app/file", "", maxUploadSize + 1, http.StatusRequestEntityTooLarge},
		{"non upload endpoint", "/api/nodes/n/services/app/file/extra", "", maxRequestBodySize + 1, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &apiServer{cfg: &Config{UIPassword: "admin"}, audit: NewAuditor(filepath.Join(t.TempDir(), "audit.log"))}
			called := false
			h := a.auth(func(w http.ResponseWriter, r *http.Request) {
				called = true
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, []byte(tt.body)) {
					t.Errorf("allowed body was not preserved: length=%d error=%v", len(body), err)
				}
				w.WriteHeader(http.StatusNoContent)
			})
			r := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body))
			r.SetBasicAuth("u", "admin")
			r.ContentLength = tt.contentLength
			w := httptest.NewRecorder()
			h(w, r)
			if w.Code != tt.want || called != (tt.want == http.StatusNoContent) {
				t.Fatalf("status=%d called=%v, want status=%d", w.Code, called, tt.want)
			}
		})
	}
}

func TestSecurityHeadersOnAllResponses(t *testing.T) {
	h := testHandler(t, &Config{Token: "tok", UIPassword: "admin"})
	for _, tt := range []struct {
		path string
		pass string
		code int
	}{
		{"/", "admin", http.StatusOK},
		{"/api/nodes", "", http.StatusUnauthorized},
		{"/missing", "admin", http.StatusNotFound},
		{"/api/files/0123456789abcdef.jar", "", http.StatusUnauthorized},
	} {
		t.Run(tt.path+tt.pass, func(t *testing.T) {
			w := req(h, http.MethodGet, tt.path, "admin", tt.pass)
			if w.Code != tt.code {
				t.Fatalf("status=%d, want %d", w.Code, tt.code)
			}
			for key, want := range map[string]string{
				"X-Content-Type-Options": "nosniff",
				"X-Frame-Options":        "DENY",
				"Referrer-Policy":        "no-referrer",
				"Cache-Control":          "no-store",
			} {
				if got := w.Header().Get(key); got != want {
					t.Errorf("%s=%q, want %q", key, got, want)
				}
			}
			for _, directive := range []string{"frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'", "form-action 'self'"} {
				if !strings.Contains(w.Header().Get("Content-Security-Policy"), directive) {
					t.Errorf("missing CSP directive %q", directive)
				}
			}
		})
	}
}

func TestEmptyTokenRejectedByAgentEndpoints(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("", paths.NodesFile())
	h := NewHandler(hub, &Config{}, paths, NewDialer(hub, "", filepath.Join(paths.Base, "dial.json"), nil))
	for _, path := range []string{"/ws/agent", "/api/files/0123456789abcdef.jar"} {
		for _, token := range []string{"", "wrong"} {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Header.Set("X-JarPilot-Token", token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("path=%s token=%q status=%d, want 401", path, token, w.Code)
			}
		}
	}
}
