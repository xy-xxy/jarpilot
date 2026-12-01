package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// Behind a port forward that rewrites the Host header, the login is refused
// with both addresses and the allowed_origins entry that lets it in.
func TestCrossSiteRefusalNamesBothAddresses(t *testing.T) {
	a := &apiServer{cfg: &Config{UIPassword: "admin-password"}, audit: NewAuditor(filepath.Join(t.TempDir(), "audit.log"))}
	login := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/login", strings.NewReader("{}"))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		a.handleLogin(w, r)
		return w
	}
	w := login("http://203.0.113.5:17700")
	body := w.Body.String()
	if w.Code != http.StatusForbidden || !strings.Contains(body, "浏览器地址 http://203.0.113.5:17700") || !strings.Contains(body, "控制端收到的地址 http://127.0.0.1:7700") || !strings.Contains(body, "allowed_origins:，下一行写“  - http://203.0.113.5:17700”") {
		t.Fatalf("refusal: %d %s", w.Code, body)
	}
	// An origin that is not one is not repeated back.
	if w := login("javascript:alert(1)"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "javascript") || !strings.Contains(w.Body.String(), "拒绝跨站请求") {
		t.Fatalf("bad origin: %d %s", w.Code, w.Body.String())
	}
	// Listed in allowed_origins, the forwarded address is let in.
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/login", nil)
	r.Header.Set("Origin", "http://203.0.113.5:17700")
	if requestOriginAllowed(r, nil) || !requestOriginAllowed(r, []string{"http://203.0.113.5:17700"}) {
		t.Fatal("allowed_origins does not let the forwarded address in")
	}
}
