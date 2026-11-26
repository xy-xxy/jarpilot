package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigurableRoleBindsAccountAndEnforcesRoutes(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(NewHub("token", paths.NodesFile()), cfg, paths, nil, accounts)
	request := func(user, pass, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.example"+path, strings.NewReader(body))
		r.SetBasicAuth(user, pass)
		if method != http.MethodGet {
			r.Header.Set("Origin", "http://console.example")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	body := `{"id":"release_ops","name":"发布运维","base":"manager","menus":["machines","services"],"actions":["service.control"]}`
	if w := request("admin", cfg.UIPassword, http.MethodPost, "/api/roles", body); w.Code != http.StatusOK {
		t.Fatalf("create role: %d %s", w.Code, w.Body.String())
	}
	var catalog struct {
		Roles []roleDefinition `json:"roles"`
	}
	listing := request("admin", cfg.UIPassword, http.MethodGet, "/api/roles", "")
	if listing.Code != http.StatusOK || json.Unmarshal(listing.Body.Bytes(), &catalog) != nil {
		t.Fatalf("list roles: %d %s", listing.Code, listing.Body.String())
	}
	for _, role := range catalog.Roles {
		if role.ID == "admin" || role.ID == "manager" || role.ID == "viewer" {
			t.Fatalf("legacy or fixed role still editable: %s", role.ID)
		}
	}
	if err := accounts.create("releaser", "release_ops", "releaser-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("releaser", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := accounts.saveRole(roleDefinition{ID: "custom_exec", Name: "自定义终端", Base: "viewer", Menus: []string{"machines"}, Actions: []string{"machine.terminal"}}); err != nil {
		t.Fatalf("role operation should be configurable beyond its preset: %v", err)
	}
	if err := accounts.create("executor", "custom_exec", "executor-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("executor", true, nil); err != nil {
		t.Fatal(err)
	}
	if w := request("executor", "executor-password-123", http.MethodPost, "/api/nodes/n/terminal", `{"command":"echo ok"}`); w.Code == http.StatusForbidden {
		t.Fatalf("selected terminal operation was still blocked by viewer preset: %s", w.Body.String())
	}
	if w := request("executor", "executor-password-123", http.MethodPost, "/api/server/upgrade", `{}`); w.Code != http.StatusForbidden {
		t.Fatalf("configurable role reached admin-only upgrade: %d", w.Code)
	}
	if w := request("releaser", "releaser-password-123", http.MethodGet, "/api/me", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"role_id":"release_ops"`) || !strings.Contains(w.Body.String(), `"role":"manager"`) {
		t.Fatalf("custom role identity: %d %s", w.Code, w.Body.String())
	}
	if w := request("releaser", "releaser-password-123", http.MethodGet, "/api/nodes/n/db", ""); w.Code != http.StatusForbidden {
		t.Fatalf("hidden database menu leaked: %d", w.Code)
	}
	if w := request("releaser", "releaser-password-123", http.MethodGet, "/api/nodes/n/sysinfo", ""); w.Code != http.StatusForbidden {
		t.Fatalf("monitoring was allowed by machine-list permission: %d", w.Code)
	}
	updated := roleDefinition{ID: "release_ops", Name: "发布运维", Base: "manager", Menus: []string{"machines", "monitoring", "services"}, Actions: []string{"service.control"}}
	if err := accounts.saveRole(updated); err != nil {
		t.Fatal(err)
	}
	if w := request("releaser", "releaser-password-123", http.MethodGet, "/api/nodes/n/sysinfo", ""); w.Code == http.StatusForbidden {
		t.Fatalf("monitoring remained forbidden after grant: %s", w.Body.String())
	}
	if w := request("releaser", "releaser-password-123", http.MethodPost, "/api/dial", `{}`); w.Code != http.StatusForbidden {
		t.Fatalf("unbound button API allowed: %d", w.Code)
	}
	if w := request("releaser", "releaser-password-123", http.MethodPost, "/api/nodes/n/services/app/start", `{}`); w.Code == http.StatusForbidden {
		t.Fatalf("bound button API denied: %s", w.Body.String())
	}
	if w := request("admin", cfg.UIPassword, http.MethodDelete, "/api/roles/release_ops", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("deleted bound role: %d", w.Code)
	}
	if w := request("admin", cfg.UIPassword, http.MethodPut, "/api/roles/admin", `{"id":"admin","name":"other","base":"admin","menus":[],"actions":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("modified super administrator: %d", w.Code)
	}
	reloaded, err := openAccounts(paths.UsersFile(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if role, ok := reloaded.rolePermissions("release_ops"); !ok || role.Name != "发布运维" || len(role.Actions) != 1 {
		t.Fatalf("role not persisted: %#v %v", role, ok)
	}
}

func TestDevelopmentAndOperationsRoleDefaults(t *testing.T) {
	roles := defaultRoles()
	for _, tc := range []struct {
		id, name string
		menu     string
	}{{"developer", "开发", "database"}, {"operator", "运维", "services"}} {
		role := roles[tc.id]
		if role.ID != tc.id || role.Name != tc.name || role.Base != tc.id {
			t.Fatalf("base role %s = %#v", tc.id, role)
		}
		found := false
		for _, menu := range role.Menus {
			if menu == tc.menu {
				found = true
			}
			if menu == "accounts" || menu == "operations" {
				t.Fatalf("%s unexpectedly received administrative menu %s", tc.id, menu)
			}
		}
		if !found {
			t.Fatalf("%s missing menu %s", tc.id, tc.menu)
		}
		monitoring := false
		for _, menu := range role.Menus {
			if menu == "monitoring" {
				monitoring = true
			}
		}
		if !monitoring {
			t.Fatalf("%s missing default monitoring menu", tc.id)
		}
	}
}

func TestOldMachineMenuMigratesToMachineAndMonitoring(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	old := `[{
      "id":"developer","name":"开发","base":"developer","menus":["machines","services"],"actions":[],"builtin":true
    }]`
	if err := os.WriteFile(filepath.Join(paths.Base, "roles.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	role, ok := accounts.rolePermissions("developer")
	if !ok {
		t.Fatal("developer role disappeared")
	}
	found := false
	for _, menu := range role.Menus {
		if menu == "monitoring" {
			found = true
		}
	}
	if !found || role.MenuVersion != roleVersion {
		t.Fatalf("old menu did not migrate: %#v", role)
	}
}
