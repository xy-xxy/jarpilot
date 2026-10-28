package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminCanChangeRoleAndResetPasswordWhileSessionsAreRevoked(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("worker", "operator", "worker-password-123"); err != nil {
		t.Fatal(err)
	}
	h := newHandler(NewHub("token", paths.NodesFile()), cfg, paths, nil, accounts)
	request := func(method, path, body string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://console.example"+path, strings.NewReader(body))
		if method != http.MethodGet {
			r.Header.Set("Origin", "http://console.example")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if csrf != "" {
			r.Header.Set("X-JarPilot-CSRF", csrf)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	login := func(username, password string) (*http.Cookie, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": username, "password": password})
		w := request(http.MethodPost, "/api/login", string(body), nil, "")
		if w.Code != http.StatusOK {
			t.Fatalf("login %s: %d %s", username, w.Code, w.Body.String())
		}
		cookie := w.Result().Cookies()[0]
		var me map[string]string
		if err := json.Unmarshal(request(http.MethodGet, "/api/me", "", cookie, "").Body.Bytes(), &me); err != nil {
			t.Fatal(err)
		}
		return cookie, me["csrf"]
	}
	adminCookie, adminCSRF := login("admin", "initial-admin-password")
	workerCookie, workerCSRF := login("worker", "worker-password-123")
	path := "/api/users/worker/role"
	if got := request(http.MethodPost, path, `{"role":"developer"}`, workerCookie, workerCSRF); got.Code != http.StatusForbidden {
		t.Fatalf("non-admin changed role: %d", got.Code)
	}
	if got := request(http.MethodPost, path, `{"role":"developer"}`, adminCookie, ""); got.Code != http.StatusForbidden {
		t.Fatalf("role change without CSRF accepted: %d", got.Code)
	}
	if got := request(http.MethodPost, path, `{"role":"developer"}`, adminCookie, adminCSRF); got.Code != http.StatusOK {
		t.Fatalf("admin role change: %d %s", got.Code, got.Body.String())
	}
	if got := request(http.MethodGet, "/api/me", "", workerCookie, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("old worker session survived role change: %d", got.Code)
	}
	workerCookie, _ = login("worker", "worker-password-123")
	if got := request(http.MethodGet, "/api/me", "", workerCookie, ""); !strings.Contains(got.Body.String(), `"role":"developer"`) {
		t.Fatalf("new role not effective: %s", got.Body.String())
	}
	if got := request(http.MethodPost, "/api/users/worker/reset", `{"password":"new-worker-password-123"}`, adminCookie, adminCSRF); got.Code != http.StatusOK {
		t.Fatalf("admin reset password: %d %s", got.Code, got.Body.String())
	}
	if got := request(http.MethodGet, "/api/me", "", workerCookie, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("old worker session survived password reset: %d", got.Code)
	}
	login("worker", "new-worker-password-123")
	if got := request(http.MethodPost, "/api/users/admin/role", `{"role":"manager"}`, adminCookie, adminCSRF); got.Code != http.StatusBadRequest {
		t.Fatalf("last admin demotion status = %d", got.Code)
	}
	if err := accounts.create("secondadmin", "admin", "second-admin-password"); err != nil {
		t.Fatal(err)
	}
	if got := request(http.MethodPost, "/api/users/admin/role", `{"role":"manager"}`, adminCookie, adminCSRF); got.Code != http.StatusOK {
		t.Fatalf("self demotion with another admin status = %d: %s", got.Code, got.Body.String())
	}
	if got := request(http.MethodGet, "/api/me", "", adminCookie, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("self-demoted admin session survived: %d", got.Code)
	}
	newCookie, _ := login("admin", "initial-admin-password")
	if got := request(http.MethodGet, "/api/me", "", newCookie, ""); !strings.Contains(got.Body.String(), `"role":"manager"`) {
		t.Fatalf("self-demoted role not applied: %s", got.Body.String())
	}
}
