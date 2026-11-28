package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Roles saved before version 4 keep what they could do: "受管服务" brings
// "发布记录", "管理备份" brings "整批回退发布" and "启动、停止、重启服务"
// brings "确认告警". Roles without those gain nothing.
func TestSavedRolesMigrateReleaseAndAlertPermissions(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	old := `[
	  {"id":"ops2","name":"运维二","base":"operator","menu_version":3,"menus":["machines","services"],"actions":["service.backup","service.control"]},
	  {"id":"files2","name":"文件","base":"viewer","menu_version":3,"menus":["machines","files"],"actions":["service.file"]},
	  {"id":"older","name":"旧角色","base":"viewer","menu_version":2,"menus":["services"],"actions":["service.add","service.backup"]}
	]`
	if err := os.WriteFile(filepath.Join(paths.Base, "roles.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		role     string
		releases bool
		actions  map[string]bool
	}{
		{"ops2", true, map[string]bool{"release.rollback": true, "monitoring.ack": true}},
		{"files2", false, map[string]bool{"release.rollback": false, "monitoring.ack": false}},
		{"older", true, map[string]bool{"release.rollback": true, "monitoring.ack": false, "service.add.nacos": true}},
	} {
		if got := accounts.menuAllowed(tc.role, "releases"); got != tc.releases {
			t.Errorf("%s 发布记录 = %v, want %v", tc.role, got, tc.releases)
		}
		for id, want := range tc.actions {
			if got := accounts.roleHasAction(tc.role, id); got != want {
				t.Errorf("%s %s = %v, want %v", tc.role, id, got, want)
			}
		}
		if role, _ := accounts.rolePermissions(tc.role); role.MenuVersion != roleVersion {
			t.Errorf("%s version %d", tc.role, role.MenuVersion)
		}
	}
	// The migration is in memory: the file is left as it was.
	if data, _ := os.ReadFile(filepath.Join(paths.Base, "roles.json")); string(data) != old {
		t.Fatalf("roles.json rewritten:\n%s", data)
	}
	// Built-in roles: everyone who could see services sees release records;
	// those who could back up and control services may roll back and
	// acknowledge.
	for _, base := range []string{"manager", "operator", "developer", "viewer"} {
		if !accounts.menuAllowed(base, "releases") {
			t.Errorf("%s cannot see release records", base)
		}
		for _, id := range []string{"release.rollback", "monitoring.ack"} {
			if got, want := accounts.roleHasAction(base, id), base != "viewer"; got != want {
				t.Errorf("%s %s = %v, want %v", base, id, got, want)
			}
		}
	}
}

// Viewing release records, rolling a release back and acknowledging alerts
// are each their own permission.
func TestReleaseAndAlertPermissionsAreSeparate(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	release := `[{"id":"r1","time":"2026-11-27T10:00:00Z","service":"app","size":1,"sha256":"00","targets":[{"node":"n","ok":false}]},
	  {"id":"r2","time":"2026-11-27T10:00:00Z","service":"app","size":1,"sha256":"00","targets":[{"node":"n","ok":false}]}]`
	if err := os.WriteFile(filepath.Join(paths.Base, "releases.json"), []byte(release), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]roleDefinition{
		"services-only": {Menus: []string{"machines", "services"}, Actions: []string{"service.backup", "service.control"}},
		"releases-view": {Menus: []string{"releases"}},
		"rollback":      {Menus: []string{"releases"}, Actions: []string{"release.rollback"}},
		"rollback-only": {Actions: []string{"release.rollback"}},
		"ack":           {Menus: []string{"monitoring"}, Actions: []string{"monitoring.ack"}},
	}
	for id, role := range roles {
		role.ID, role.Name, role.Base = id, id, "viewer"
		if err := accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
		if err := accounts.create("u-"+id, id, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess("u-"+id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	request := func(user, method, path, body string) (int, string) {
		var data []byte
		if body != "" {
			data = []byte(body)
		}
		w := basicRequest(t, h, method, path, "u-"+user, "test-password-123", data)
		return w.Code, w.Body.String()
	}
	for _, tc := range []struct {
		user, method, path, body string
		status                   int
		contains                 string
	}{
		{"services-only", http.MethodGet, "/api/releases", "", http.StatusForbidden, ""},
		{"releases-view", http.MethodGet, "/api/releases", "", http.StatusOK, `"id":"r1"`},
		{"services-only", http.MethodPost, "/api/releases/r1/rollback", "", http.StatusForbidden, ""},
		{"releases-view", http.MethodPost, "/api/releases/r1/rollback", "", http.StatusForbidden, ""},
		{"rollback-only", http.MethodPost, "/api/releases/r1/rollback", "", http.StatusForbidden, "发布记录"},
		{"rollback", http.MethodPost, "/api/releases/r1/rollback", "", http.StatusOK, `"skipped":true`},
		{"services-only", http.MethodPost, "/api/events/ack", `{"all":true}`, http.StatusForbidden, ""},
		{"ack", http.MethodPost, "/api/events/ack", `{"all":true}`, http.StatusOK, `"acked"`},
	} {
		status, body := request(tc.user, tc.method, tc.path, tc.body)
		if status != tc.status || !strings.Contains(body, tc.contains) {
			t.Errorf("%s %s %s: %d %s, want %d containing %q", tc.user, tc.method, tc.path, status, body, tc.status, tc.contains)
		}
	}
	// The built-in operator keeps both, as before.
	if err := accounts.create("ops", "operator", "test-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("ops", true, nil); err != nil {
		t.Fatal(err)
	}
	if w := basicRequest(t, h, http.MethodPost, "/api/releases/r2/rollback", "ops", "test-password-123", nil); w.Code != http.StatusOK {
		t.Fatalf("operator rolling back: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, h, http.MethodPost, "/api/events/ack", "ops", "test-password-123", []byte(`{"all":true}`)); w.Code != http.StatusOK {
		t.Fatalf("operator acknowledging: %d %s", w.Code, w.Body.String())
	}
}
