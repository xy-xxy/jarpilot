package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestNodeVisibilityPerAccountAndPersistence(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", ViewerPassword: "legacy-viewer-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("dev1", "developer", "developer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("mgr1", "manager", "manager-password-123"); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	hub.nodes["a"] = &nodeEntry{info: proto.NodeInfo{ID: "a", Name: "visible-agent"}}
	hub.nodes["b"] = &nodeEntry{info: proto.NodeInfo{ID: "b", Name: "hidden-agent"}}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	request := func(user, pass, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.SetBasicAuth(user, pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	dev := func(method, path string) *httptest.ResponseRecorder {
		return request("dev1", "developer-password-123", method, path, "")
	}
	if got := dev(http.MethodGet, "/api/nodes"); got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != "[]" {
		t.Fatalf("new account nodes: %d %s", got.Code, got.Body.String())
	}
	if got := dev(http.MethodGet, "/api/nodes/a/sysinfo"); got.Code != http.StatusNotFound {
		t.Fatalf("ungranted node: %d", got.Code)
	}
	if got := request("mgr1", "manager-password-123", http.MethodPut, "/api/users/dev1/nodes", `{"all_nodes":true}`); got.Code != http.StatusForbidden {
		t.Fatalf("manager granted nodes: %d", got.Code)
	}
	grant := request("admin", "initial-admin-password", http.MethodPut, "/api/users/dev1/nodes", `{"all_nodes":false,"node_ids":["a"]}`)
	if grant.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", grant.Code, grant.Body.String())
	}
	var views []NodeView
	if got := dev(http.MethodGet, "/api/nodes"); got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &views) != nil || len(views) != 1 || views[0].ID != "a" {
		t.Fatalf("filtered nodes: %d %+v", got.Code, views)
	}
	if got := dev(http.MethodGet, "/api/nodes/b/sysinfo"); got.Code != http.StatusNotFound {
		t.Fatalf("hidden direct access: %d", got.Code)
	}
	if got := dev(http.MethodPost, "/api/nodes/b/services"); got.Code != http.StatusNotFound {
		t.Fatalf("hidden mutation: %d", got.Code)
	}
	if got := dev(http.MethodGet, "/api/nodes/a/sysinfo"); got.Code != http.StatusBadGateway {
		t.Fatalf("visible offline node: %d", got.Code)
	}
	var summary struct {
		Nodes int `json:"nodes"`
	}
	if got := dev(http.MethodGet, "/api/server/info"); got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &summary) != nil || summary.Nodes != 1 {
		t.Fatalf("server info leaked hidden node count: %d %+v", got.Code, summary)
	}
	if got := request("mgr1", "manager-password-123", http.MethodGet, "/api/server/logs", ""); got.Code != http.StatusForbidden {
		t.Fatalf("scoped manager read server logs: %d", got.Code)
	}
	if got := request("admin", "initial-admin-password", http.MethodPut, "/api/users/dev1/nodes", `{"node_ids":["unknown"]}`); got.Code != http.StatusBadRequest {
		t.Fatalf("unknown grant: %d", got.Code)
	}
	reloaded, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil || !reloaded.canViewNode("dev1", "a") || reloaded.canViewNode("dev1", "b") {
		t.Fatalf("persisted visibility: %v", err)
	}
	if !reloaded.canViewNode("viewer", "a") || !reloaded.canViewNode("viewer", "b") {
		t.Fatal("legacy viewer visibility changed")
	}
	login := httptest.NewRecorder()
	h.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"dev1","password":"developer-password-123"}`)))
	if login.Code != http.StatusOK || len(login.Result().Cookies()) == 0 {
		t.Fatalf("developer login: %d", login.Code)
	}
	checkSessionNodes := func() string {
		r := httptest.NewRequest(http.MethodGet, "/api/nodes", nil)
		r.AddCookie(login.Result().Cookies()[0])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return strings.TrimSpace(w.Body.String())
	}
	if got := checkSessionNodes(); !strings.Contains(got, `"id":"a"`) {
		t.Fatalf("session lost granted node: %s", got)
	}
	if err := accounts.setNodeAccess("dev1", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := checkSessionNodes(); got != "[]" {
		t.Fatalf("same session retained revoked node: %s", got)
	}
	if got := request("admin", "initial-admin-password", http.MethodPut, "/api/users/admin/nodes", `{"all_nodes":false}`); got.Code != http.StatusBadRequest {
		t.Fatalf("restricted superadmin: %d", got.Code)
	}
}
