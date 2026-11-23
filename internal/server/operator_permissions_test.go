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

func TestOperatorPermissionAllowlist(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, "/api/dial", true},
		{http.MethodPost, "/api/dial/remove", true},
		{http.MethodPost, "/api/dial/reconnect", true},
		{http.MethodPost, "/api/nodes/n/reboot", false},
		{http.MethodPost, "/api/nodes/n/jar-preflight", true},
		{http.MethodPost, "/api/nodes/n/reboot/cancel", false},
		{http.MethodDelete, "/api/nodes/n", true},
		{http.MethodPost, "/api/nodes/n/services", true},
		{http.MethodPut, "/api/nodes/n/services/app", true},
		{http.MethodDelete, "/api/nodes/n/services/app", true},
		{http.MethodPost, "/api/nodes/n/services/app/restart", true},
		{http.MethodPost, "/api/nodes/n/services/app/files/mkdir", true},
		{http.MethodPost, "/api/nodes/n/services/app/files/move", true},
		{http.MethodPost, "/api/nodes/n/existing-service/inspect", true},
		{http.MethodPost, "/api/nodes/n/tomcat", true},
		{http.MethodPost, "/api/dial/legacy", false},
		{http.MethodPost, "/api/dial/reboot", false},
		{http.MethodPost, "/api/users", false},
		{http.MethodPost, "/api/server/upgrade", false},
		{http.MethodPost, "/api/nodes/n/agent", false},
		{http.MethodPost, "/api/nodes/n/jdks", false},
		{http.MethodPost, "/api/nodes/n/nginx", false},
		{http.MethodPost, "/api/nodes/n/db", false},
		{http.MethodPost, "/api/node-groups", false},
	} {
		if got := roleMayMutate("operator", tc.method, tc.path); got != tc.want {
			t.Errorf("roleMayMutate(operator,%q,%q)=%v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestOperatorCanMaintainNodesButNotAdministerServer(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "admin-initial-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("ops", "operator", "operator-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("ops", true, nil); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("tok", paths.NodesFile())
	var actions []string
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(m *proto.Message) error {
		actions = append(actions, m.Action)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{conn: conn, info: proto.NodeInfo{ID: "n", Name: "node", MachineReboot: true, RebootControl: true, ExistingServices: true}}
	dialer := NewDialer(hub, "tok", filepath.Join(paths.Base, "dial.json"), nil)
	h := newHandler(hub, &Config{UIPassword: "admin-initial-password"}, paths, dialer, accounts)
	request := func(user, pass, method, path, body string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.SetBasicAuth(user, pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/services", `{}`); got != http.StatusOK {
		t.Fatalf("add service status=%d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/services/app/restart", `{}`); got != http.StatusOK {
		t.Fatalf("restart service status=%d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/services/app/files/mkdir", `{"path":"configs"}`); got != http.StatusOK {
		t.Fatalf("create folder status=%d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/services/app/files/move", `{"path":"x.txt","destination":"configs"}`); got != http.StatusOK {
		t.Fatalf("move file status=%d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/reboot", `{}`); got != http.StatusForbidden {
		t.Fatalf("reboot machine status=%d", got)
	}
	if len(actions) < 6 || actions[0] != proto.ActionAdd || actions[2] != proto.ActionRestart || actions[4] != proto.ActionCreateDir || actions[5] != proto.ActionMoveFile {
		t.Fatalf("unexpected node actions: %v", actions)
	}
	for _, action := range actions {
		if action == proto.ActionMachineReboot {
			t.Fatal("operator triggered machine reboot")
		}
	}
	for _, path := range []string{"/api/users", "/api/server/upgrade", "/api/nodes/n/agent", "/api/nodes/n/db", "/api/dial/legacy"} {
		if got := request("ops", "operator-password-123", http.MethodPost, path, `{}`); got != http.StatusForbidden {
			t.Errorf("operator entered admin route %s: %d", path, got)
		}
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/dial", `{"endpoint":"legacy://127.0.0.1:1"}`); got != http.StatusForbidden {
		t.Fatalf("operator enabled legacy dialing: %d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/dial", `{"endpoint":"127.0.0.1:1"}`); got != http.StatusOK {
		t.Fatalf("operator add machine status=%d", got)
	}
	conn.dialEndpoint = "127.0.0.1:1"
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/dial/reconnect", `{"endpoint":"127.0.0.1:1"}`); got != http.StatusOK {
		t.Fatalf("operator refresh connection status=%d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/reboot", `{}`); got != http.StatusForbidden {
		t.Fatalf("dialled machine reboot should default disabled: %d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/dial/reboot", `{"endpoint":"127.0.0.1:1","allowed":true}`); got != http.StatusForbidden {
		t.Fatalf("operator changed reboot switch: %d", got)
	}
	if got := request("admin", "admin-initial-password", http.MethodPost, "/api/dial/reboot", `{"endpoint":"127.0.0.1:1","allowed":true}`); got != http.StatusOK {
		t.Fatalf("admin enabled reboot switch: %d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/reboot", `{}`); got != http.StatusForbidden {
		t.Fatalf("operator rebooted dialled machine despite switch: %d", got)
	}
	if got := request("admin", "admin-initial-password", http.MethodPost, "/api/nodes/n/reboot", `{}`); got != http.StatusAccepted {
		t.Fatalf("admin could not reboot dialled machine: %d", got)
	}
	if got := request("admin", "admin-initial-password", http.MethodPost, "/api/dial/reboot", `{"endpoint":"127.0.0.1:1","allowed":false}`); got != http.StatusOK {
		t.Fatalf("admin disabled reboot switch: %d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodPost, "/api/nodes/n/reboot/cancel", `{}`); got != http.StatusForbidden {
		t.Fatalf("operator cancelled pending machine reboot: %d", got)
	}
	if got := request("admin", "admin-initial-password", http.MethodPost, "/api/nodes/n/reboot/cancel", `{}`); got != http.StatusOK {
		t.Fatalf("admin could not cancel pending reboot after switch disabled: %d", got)
	}
	if got := request("ops", "operator-password-123", http.MethodGet, "/api/users", ""); got != http.StatusForbidden {
		t.Fatalf("operator listed accounts: %d", got)
	}
	if err := dialer.Remove("127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
}
