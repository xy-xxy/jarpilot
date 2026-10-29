package server

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserLoginAccountsPasswordAndLogout(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	h := newHandler(hub, cfg, paths, nil, accounts)
	request := func(method, path, body string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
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
	if got := request("GET", "/", "", nil, ""); got.Code != http.StatusSeeOther || got.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated page status=%d location=%q", got.Code, got.Header().Get("Location"))
	}
	legacyBrowser := httptest.NewRequest("GET", "http://console.example/", nil)
	legacyBrowser.SetBasicAuth("admin", "initial-admin-password")
	legacyResult := httptest.NewRecorder()
	h.ServeHTTP(legacyResult, legacyBrowser)
	if legacyResult.Code != http.StatusSeeOther {
		t.Fatalf("browser Basic Auth bypassed login page: %d", legacyResult.Code)
	}
	if got := request("GET", "/login", "", nil, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "登录控制台") {
		t.Fatalf("login page unavailable: %d", got.Code)
	}
	login := request("POST", "/api/login", `{"username":"admin","password":"initial-admin-password"}`, nil, "")
	if login.Code != http.StatusOK || len(login.Result().Cookies()) != 1 {
		t.Fatalf("admin login status=%d cookies=%v", login.Code, login.Result().Cookies())
	}
	cookie := login.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("login cookie lacks browser protections")
	}
	me := request("GET", "/api/me", "", cookie, "")
	var identity map[string]string
	if err := json.Unmarshal(me.Body.Bytes(), &identity); err != nil || identity["role"] != "admin" || identity["username"] != "admin" || identity["csrf"] == "" {
		t.Fatalf("identity=%v error=%v", identity, err)
	}
	createBody := `{"username":"reader","role":"viewer","password":"reader-password-123"}`
	if got := request("POST", "/api/users", createBody, cookie, ""); got.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF accepted: %d", got.Code)
	}
	if got := request("POST", "/api/users", createBody, cookie, identity["csrf"]); got.Code != http.StatusCreated {
		t.Fatalf("create user status=%d: %s", got.Code, got.Body.String())
	}
	operatorCreate := `{"username":"ops","role":"operator","password":"operator-password-123"}`
	if got := request("POST", "/api/users", operatorCreate, cookie, identity["csrf"]); got.Code != http.StatusCreated {
		t.Fatalf("create operator status=%d: %s", got.Code, got.Body.String())
	}
	if err := accounts.setNodeAccess("ops", true, nil); err != nil {
		t.Fatal(err)
	}
	operatorLogin := request("POST", "/api/login", `{"username":"ops","password":"operator-password-123"}`, nil, "")
	if operatorLogin.Code != http.StatusOK || !strings.Contains(operatorLogin.Body.String(), `"role":"operator"`) {
		t.Fatalf("operator login status=%d: %s", operatorLogin.Code, operatorLogin.Body.String())
	}
	operatorCookie := operatorLogin.Result().Cookies()[0]
	if got := request("GET", "/api/users", "", operatorCookie, ""); got.Code != http.StatusForbidden {
		t.Fatalf("operator listed accounts: %d", got.Code)
	}
	operatorMe := request("GET", "/api/me", "", operatorCookie, "")
	var operatorIdentity map[string]string
	_ = json.Unmarshal(operatorMe.Body.Bytes(), &operatorIdentity)
	if got := request("POST", "/api/nodes/missing/services", `{}`, operatorCookie, operatorIdentity["csrf"]); got.Code != http.StatusBadGateway {
		t.Fatalf("operator service route was blocked before node lookup: %d", got.Code)
	}
	viewer := request("POST", "/api/login", `{"username":"reader","password":"reader-password-123"}`, nil, "")
	if viewer.Code != http.StatusOK {
		t.Fatalf("viewer login status=%d: %s", viewer.Code, viewer.Body.String())
	}
	viewerCookie := viewer.Result().Cookies()[0]
	if got := request("GET", "/api/users", "", viewerCookie, ""); got.Code != http.StatusForbidden {
		t.Fatalf("viewer listed accounts: %d", got.Code)
	}
	if got := request("POST", "/api/nodes/missing/reboot", `{}`, viewerCookie, ""); got.Code != http.StatusForbidden {
		t.Fatalf("viewer rebooted machine: %d", got.Code)
	}
	viewerMe := request("GET", "/api/me", "", viewerCookie, "")
	var viewerIdentity map[string]string
	_ = json.Unmarshal(viewerMe.Body.Bytes(), &viewerIdentity)
	change := `{"old_password":"reader-password-123","new_password":"changed-reader-password-123"}`
	if got := request("POST", "/api/users/password", change, viewerCookie, viewerIdentity["csrf"]); got.Code != http.StatusOK {
		t.Fatalf("viewer password change status=%d: %s", got.Code, got.Body.String())
	}
	if got := request("GET", "/api/me", "", viewerCookie, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("old viewer session remained valid: %d", got.Code)
	}
	if got := request("POST", "/api/login", `{"username":"reader","password":"reader-password-123"}`, nil, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("old password remained valid: %d", got.Code)
	}
	if got := request("POST", "/api/login", `{"username":"reader","password":"changed-reader-password-123"}`, nil, ""); got.Code != http.StatusOK {
		t.Fatalf("new password rejected: %d", got.Code)
	}
	reset := request("POST", "/api/users/reader/reset", `{"password":"reset-reader-password-123"}`, cookie, identity["csrf"])
	if reset.Code != http.StatusOK {
		t.Fatalf("admin reset status=%d: %s", reset.Code, reset.Body.String())
	}
	if got := request("POST", "/api/login", `{"username":"reader","password":"changed-reader-password-123"}`, nil, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("password reset did not invalidate old password: %d", got.Code)
	}
	if got := request("POST", "/api/login", `{"username":"reader","password":"reset-reader-password-123"}`, nil, ""); got.Code != http.StatusOK {
		t.Fatalf("reset password rejected: %d", got.Code)
	}
	if got := request("DELETE", "/api/users/reader", "", cookie, identity["csrf"]); got.Code != http.StatusOK {
		t.Fatalf("delete user status=%d: %s", got.Code, got.Body.String())
	}
	if got := request("POST", "/api/login", `{"username":"reader","password":"reset-reader-password-123"}`, nil, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("deleted account could log in: %d", got.Code)
	}
	if got := request("POST", "/api/logout", "", cookie, identity["csrf"]); got.Code != http.StatusOK {
		t.Fatalf("logout status=%d", got.Code)
	}
	if got := request("GET", "/api/me", "", cookie, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("logout did not revoke session: %d", got.Code)
	} else if got.Header().Get("WWW-Authenticate") != "" {
		t.Fatal("unauthenticated API response triggered browser Basic Auth dialog")
	}
	cli := httptest.NewRequest("GET", "http://console.example/api/nodes", nil)
	cli.SetBasicAuth("admin", "initial-admin-password")
	cliResult := httptest.NewRecorder()
	h.ServeHTTP(cliResult, cli)
	if cliResult.Code != http.StatusOK {
		t.Fatalf("CLI Basic Auth failed: %d", cliResult.Code)
	}
	cliWrongUser := httptest.NewRequest("GET", "http://console.example/api/nodes", nil)
	cliWrongUser.SetBasicAuth("someone-else", "initial-admin-password")
	wrongResult := httptest.NewRecorder()
	h.ServeHTTP(wrongResult, cliWrongUser)
	if wrongResult.Code != http.StatusUnauthorized {
		t.Fatalf("CLI accepted wrong account name: %d", wrongResult.Code)
	}
	data, err := os.ReadFile(paths.UsersFile())
	if err != nil || strings.Contains(string(data), "reader-password-123") {
		t.Fatal("account file contains plaintext password")
	}
}

func TestNewRolesEnforcedByHTTP(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "superadmin-password"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []struct{ name, role string }{{"manager1", "manager"}, {"developer1", "developer"}} {
		if err := accounts.create(user.name, user.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(user.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	h := newHandler(NewHub("token", paths.NodesFile()), cfg, paths, nil, accounts)
	check := func(user, method, path string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		r.SetBasicAuth(user, map[string]string{"manager1": "test-password-123", "developer1": "test-password-123"}[user])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s %s %s: got %d, want %d: %s", user, method, path, w.Code, want, w.Body.String())
		}
	}
	check("manager1", http.MethodGet, "/api/operations", http.StatusOK)
	check("manager1", http.MethodGet, "/api/users", http.StatusOK)
	check("manager1", http.MethodPost, "/api/server/upgrade", http.StatusForbidden)
	check("developer1", http.MethodGet, "/api/operations", http.StatusForbidden)
	check("developer1", http.MethodPost, "/api/nodes/missing/reboot", http.StatusForbidden)
	check("developer1", http.MethodPost, "/api/nodes/missing/services/app/start", http.StatusBadGateway)
	check("developer1", http.MethodPost, "/api/nodes/missing/db/main/data", http.StatusBadRequest)
}

func TestAccountMigrationAndLastAdmin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	accounts, err := openAccounts(path, &Config{UIPassword: "old-admin-password", ViewerPassword: "old-viewer-password"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := accounts.authenticate("admin", "old-admin-password"); !ok {
		t.Fatal("admin migration failed")
	}
	if _, ok := accounts.authenticate("viewer", "old-viewer-password"); !ok {
		t.Fatal("viewer migration failed")
	}
	if err := accounts.delete("admin"); err == nil {
		t.Fatal("last administrator was deleted")
	}
	if err := accounts.create("second-admin", "admin", "second-admin-password"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.delete("admin"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := openAccounts(path, nil)
	if err != nil || len(reloaded.list()) != 2 {
		t.Fatalf("account update did not persist: %v, %v", reloaded, err)
	}
}

func TestAccountPasswordMinimumEightCharacters(t *testing.T) {
	accounts, err := openAccounts(filepath.Join(t.TempDir(), "users.json"), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("short", "viewer", "1234567"); err == nil {
		t.Fatal("seven-character password was accepted")
	}
	if err := accounts.create("eight", "viewer", "k7!Qz2$p"); err != nil {
		t.Fatalf("eight-character password was rejected: %v", err)
	}
	if err := accounts.setPassword("eight", "1234567"); err == nil {
		t.Fatal("seven-character replacement password was accepted")
	}
	if err := accounts.setPassword("eight", "m4#Tq8@v"); err != nil {
		t.Fatalf("eight-character replacement password was rejected: %v", err)
	}
	if _, ok := accounts.authenticate("eight", "m4#Tq8@v"); !ok {
		t.Fatal("updated eight-character password did not authenticate")
	}
}

func TestProgramMigratesPasswordsOutOfServerConfig(t *testing.T) {
	p := NewProgram(t.TempDir())
	if err := os.WriteFile(p.paths.Config(), []byte("listen_addr: 127.0.0.1:7700\ntoken: test-token\nui_password: old-admin-password\nviewer_password: old-viewer-password\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previousLog := log.Writer()
	t.Cleanup(func() {
		log.SetOutput(previousLog)
		if p.logFile != nil {
			_ = p.logFile.Close()
		}
	})
	if err := p.setup(); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(p.paths.Config())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), "old-admin-password") || strings.Contains(string(config), "old-viewer-password") {
		t.Fatal("legacy plaintext passwords remained in server.yaml")
	}
	users, err := os.ReadFile(p.paths.UsersFile())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(users), "old-admin-password") {
		t.Fatal("users.json contains plaintext password")
	}
	if _, ok := p.accounts.authenticate("admin", "old-admin-password"); !ok {
		t.Fatal("migrated admin cannot log in")
	}
	if _, ok := p.accounts.authenticate("viewer", "old-viewer-password"); !ok {
		t.Fatal("migrated viewer cannot log in")
	}
	reloaded, err := LoadOrInitConfig(p.paths.Config())
	if err != nil || reloaded.UIPassword != "" {
		t.Fatalf("config regenerated a plaintext password after migration: %#v, %v", reloaded, err)
	}
}
