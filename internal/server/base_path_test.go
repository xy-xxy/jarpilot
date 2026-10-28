package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestServerBasePathServesConsoleAPIAndLogin(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{BasePath: "/jarpilot", Token: "agent-token", UIPassword: "admin-password"}
	hub := NewHub(cfg.Token, filepath.Join(paths.Base, "nodes.json"))
	handler := NewHandler(hub, cfg, paths, nil)
	for _, tc := range []struct {
		path     string
		auth     bool
		code     int
		location string
	}{
		{"/jarpilot/", true, http.StatusOK, ""},
		{"/jarpilot/api/nodes", true, http.StatusOK, ""},
		{"/jarpilot/login", false, http.StatusOK, ""},
		{"/jarpilot/", false, http.StatusSeeOther, "/jarpilot/login"},
	} {
		r := httptest.NewRequest(http.MethodGet, "http://console.example"+tc.path, nil)
		if tc.auth {
			r.SetBasicAuth("admin", cfg.UIPassword)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.code || tc.location != "" && w.Header().Get("Location") != tc.location {
			t.Fatalf("GET %s: code=%d location=%q", tc.path, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestValidBasePath(t *testing.T) {
	for _, path := range []string{"", "/jarpilot", "/ops/jarpilot"} {
		if !validBasePath(path) {
			t.Fatalf("valid path %q rejected", path)
		}
	}
	for _, path := range []string{"/", "jarpilot", "//jarpilot", "/../jarpilot", "/jarpilot/", "/jarpilot?x=1"} {
		if validBasePath(path) {
			t.Fatalf("invalid path %q accepted", path)
		}
	}
}
