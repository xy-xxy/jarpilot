package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

const rolesTestPassword = "test-password-123"

// newRolesTestServer opens accounts with one account per role id given, each
// seeing every machine, and the handler serving them.
func newRolesTestServer(t *testing.T, roles map[string]roleDefinition, users map[string]string) (http.Handler, *accountStore) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for id, role := range roles {
		role.ID, role.Name = id, id
		if err := accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
	}
	for user, role := range users {
		if err := accounts.create(user, role, rolesTestPassword); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(user, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	return newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts), accounts
}

// Every account signs out and changes its own password, custom roles included.
func TestCustomRolesSignOutAndChangeTheirPassword(t *testing.T) {
	h, _ := newRolesTestServer(t, map[string]roleDefinition{
		"custom": {Base: "viewer", Menus: []string{"dashboard"}},
	}, map[string]string{"u-custom": "custom"})
	body, _ := json.Marshal(map[string]string{"old_password": rolesTestPassword, "new_password": "another-password-456"})
	if w := basicRequest(t, h, http.MethodPost, "/api/users/password", "u-custom", rolesTestPassword, body); w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, h, http.MethodPost, "/api/logout", "u-custom", "another-password-456", nil); w.Code == http.StatusForbidden {
		t.Fatalf("logout refused: %s", w.Body.String())
	}
}

// The task list and the operation record follow the "操作任务与审计" menu;
// cancelling still needs its own operation.
func TestOperationRecordsFollowTheMenu(t *testing.T) {
	h, _ := newRolesTestServer(t, map[string]roleDefinition{
		"auditor": {Base: "viewer", Menus: []string{"dashboard", "operations"}, Actions: []string{"machine.web"}},
		"plain":   {Base: "viewer", Menus: []string{"dashboard"}, Actions: []string{"machine.web"}},
	}, map[string]string{"u-auditor": "auditor", "u-plain": "plain", "op1": "operator", "mgr": "manager"})
	for _, tc := range []struct {
		user string
		want int
	}{{"u-auditor", http.StatusOK}, {"mgr", http.StatusOK}, {"u-plain", http.StatusForbidden}, {"op1", http.StatusForbidden}} {
		for _, path := range []string{"/api/operations", "/api/audit"} {
			if w := basicRequest(t, h, http.MethodGet, path, tc.user, rolesTestPassword, nil); w.Code != tc.want {
				t.Errorf("%s GET %s: %d, want %d (%s)", tc.user, path, w.Code, tc.want, w.Body.String())
			}
		}
	}
	body, _ := json.Marshal(map[string]string{"id": "missing"})
	if w := basicRequest(t, h, http.MethodPost, "/api/operations/cancel", "u-auditor", rolesTestPassword, body); w.Code != http.StatusForbidden {
		t.Errorf("auditor cancelled without the operation: %d", w.Code)
	}
}

// Buttons shown for an operation reach the server with that operation:
// labelling with "添加机器", the JAR preflight while adding a service, a JAR
// rollback with "更新与回滚 JAR" and the backup before a front-end upload
// with "上传与编辑文件". Roles without them are still turned away.
func TestOperationsReachTheEndpointsTheirButtonsCall(t *testing.T) {
	all := []string{"dashboard", "machines", "services", "files"}
	h, _ := newRolesTestServer(t, map[string]roleDefinition{
		"adder":  {Base: "viewer", Menus: all, Actions: []string{"service.add"}},
		"jar":    {Base: "viewer", Menus: all, Actions: []string{"service.jar"}},
		"files":  {Base: "viewer", Menus: all, Actions: []string{"service.file"}},
		"nobody": {Base: "viewer", Menus: all, Actions: []string{"service.logs"}},
	}, map[string]string{"dev": "developer", "u-adder": "adder", "u-jar": "jar", "u-files": "files", "u-nobody": "nobody"})
	for _, tc := range []struct {
		user, path string
		body       any
	}{
		{"dev", "/api/nodes/n/label", map[string]string{"label": "订单"}},
		{"u-adder", "/api/nodes/n/jar-preflight", map[string]string{"jar": "/opt/a.jar"}},
		{"u-jar", "/api/nodes/n/services/a/rollback", map[string]string{"file": "a.jar.bak"}},
		{"u-files", "/api/nodes/n/services/a/webdir/backup", map[string]string{"scope": "web:0"}},
	} {
		body, _ := json.Marshal(tc.body)
		if w := basicRequest(t, h, http.MethodPost, tc.path, tc.user, rolesTestPassword, body); w.Code == http.StatusForbidden {
			t.Errorf("%s POST %s refused: %s", tc.user, tc.path, w.Body.String())
		}
		if w := basicRequest(t, h, http.MethodPost, tc.path, "u-nobody", rolesTestPassword, body); w.Code != http.StatusForbidden {
			t.Errorf("u-nobody POST %s: %d", tc.path, w.Code)
		}
	}
}

// A console opened by a role granted the operation beyond its base keeps
// working: the page and each request through it are judged as the opening
// request was.
func TestConsolesFollowTheRoleThatOpenedThem(t *testing.T) {
	_, accounts := newRolesTestServer(t, map[string]roleDefinition{
		"console": {Base: "viewer", Menus: []string{"services"}, Actions: []string{"service.console"}},
		"crest":   {Base: "operator", Menus: []string{"proxy"}, Actions: []string{"proxy.manage"}},
		"plain":   {Base: "viewer", Menus: []string{"services", "proxy"}},
	}, nil)
	a := &apiServer{accounts: accounts}
	const service, crest = "/api/nodes/n/services/s/console", "/api/nodes/n/nginx/console"
	for _, tc := range []struct {
		role, base, path string
		allowed          func(string) bool
		want             bool
	}{
		{"console", "viewer", service, canAddService, true},
		{"crest", "operator", crest, canManageProxy, true},
		{"developer", "developer", crest, canManageProxy, true},
		{"plain", "viewer", service, canAddService, false},
		{"plain", "viewer", crest, canManageProxy, false},
		{"operator", "operator", crest, canManageProxy, false},
	} {
		p := principal{Username: "u", Role: tc.base, RoleID: tc.role}
		if got := a.consoleRoleAllowed(p, tc.path, tc.allowed); got != tc.want {
			t.Errorf("%s %s = %v, want %v", tc.role, tc.path, got, tc.want)
		}
	}
}

// A release that also touched machines the account cannot see is marked, so
// the page does not offer a rollback the server refuses.
func TestReleasesShownWithoutSomeMachinesAreMarked(t *testing.T) {
	_, accounts := newRolesTestServer(t, nil, map[string]string{"some": "operator", "every": "operator"})
	if err := accounts.setNodeAccess("some", false, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{accounts: accounts}
	record := releaseRecord{ID: "r1", Targets: []releaseTarget{{Node: "a", OK: true, Backup: "x"}, {Node: "b", OK: true, Backup: "y"}}}
	if got := a.visibleRelease(principal{Username: "some", Role: "operator", RoleID: "operator"}, record); got == nil || !got.Partial || len(got.Targets) != 1 {
		t.Fatalf("limited account: %+v", got)
	}
	if got := a.visibleRelease(principal{Username: "every", Role: "operator", RoleID: "operator"}, record); got == nil || got.Partial || len(got.Targets) != 2 {
		t.Fatalf("account seeing all: %+v", got)
	}
}
