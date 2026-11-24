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

// The scripts share one global scope: a let or const that repeats a name of
// another script stops that whole script from loading.
func TestAppScriptsDeclareGlobalsOnce(t *testing.T) {
	entries, err := appScriptFS.ReadDir("web/app")
	if err != nil {
		t.Fatal(err)
	}
	declaration := regexp.MustCompile(`(?m)^(let|const|class|(?:async )?function) (.*)$`)
	name := regexp.MustCompile(`^[A-Za-z_$][\w$]*`)
	seen := map[string]string{}
	for _, entry := range entries {
		data, err := appScriptFS.ReadFile("web/app/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range declaration.FindAllStringSubmatch(string(data), -1) {
			names := []string{name.FindString(match[2])}
			if match[1] == "let" {
				// let a = 1, b, c = 2;
				for _, more := range regexp.MustCompile(`, ([A-Za-z_$][\w$]*)(?: =|,|;)`).FindAllStringSubmatch(match[2], -1) {
					names = append(names, more[1])
				}
			}
			for _, declared := range names {
				if declared == "" {
					continue
				}
				kind := strings.TrimPrefix(match[1], "async ")
				if other, ok := seen[declared]; ok && (kind != "function" || !strings.HasPrefix(other, "function ")) {
					t.Errorf("%s declares %s, also declared in %s", entry.Name(), declared, other)
				}
				seen[declared] = kind + " " + entry.Name()
			}
		}
	}
}
