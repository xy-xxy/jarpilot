package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestIndexReferencesEveryEmbeddedAppScript(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	refs := regexp.MustCompile(`<script src="assets/app/([^"]+)"></script>`).FindAllStringSubmatch(string(html), -1)
	entries, err := appScriptFS.ReadDir("web/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) == 0 || len(refs) != len(entries) {
		t.Fatalf("index.html references %d scripts, %d embedded", len(refs), len(entries))
	}
	a := &apiServer{}
	for _, ref := range refs {
		w := httptest.NewRecorder()
		a.handleAppScript(w, httptest.NewRequest(http.MethodGet, "/assets/app/"+ref[1], nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/javascript") || w.Header().Get("Cache-Control") != "no-store" || w.Body.Len() == 0 {
			t.Fatalf("serving %s: code=%d type=%q cache=%q", ref[1], w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
		}
	}
}

func TestAppScriptRejectsOtherPaths(t *testing.T) {
	a := &apiServer{}
	for _, path := range []string{"/assets/app/../index.html", "/assets/app/core.js.map", "/assets/app/", "/assets/app/Core.js", "/assets/app/missing.js"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/assets/app/x.js", nil)
		r.URL.Path = path
		a.handleAppScript(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: code %d, want 404", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	a.handleAppScript(w, httptest.NewRequest(http.MethodPost, "/assets/app/core.js", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: code %d", w.Code)
	}
}
