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

func TestTerminalAPIAllowsOnlyManagersWithVisibleSupportedAgent(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", ViewerPassword: "viewer-password-123", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct{ name, role string }{{"manager1", "manager"}, {"operator1", "operator"}, {"developer1", "developer"}} {
		if err := accounts.create(u.name, u.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(u.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	calls := 0
	conn.writeFn = func(msg *proto.Message) error {
		if msg.Action != proto.ActionTerminalExec {
			t.Fatalf("action %s", msg.Action)
		}
		var p proto.TerminalExecPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil || p.Command != "echo ok" || p.TimeoutSeconds != 30 {
			t.Fatalf("payload %+v, %v", p, err)
		}
		calls++
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"output":"ok","exit_code":0,"duration_ms":1}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", TerminalExec: true}, conn: conn}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	request := func(username, password, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/terminal", strings.NewReader(body))
		r.SetBasicAuth(username, password)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, role := range []string{"operator1", "developer1"} {
		if got := request(role, "test-password-123", `{"command":"echo ok"}`); got.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", role, got.Code)
		}
	}
	if got := request("viewer", "viewer-password-123", `{"command":"echo ok"}`); got.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", got.Code)
	}
	if calls != 0 {
		t.Fatal("unauthorized command reached Agent")
	}
	for _, u := range []struct{ username, password string }{{"manager1", "test-password-123"}, {"admin", "initial-admin-password"}} {
		if got := request(u.username, u.password, `{"command":"echo ok"}`); got.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", u.username, got.Code, got.Body.String())
		}
	}
	if calls != 2 {
		t.Fatalf("Agent calls = %d", calls)
	}
	if got := request("admin", "initial-admin-password", `{"command":" "}`); got.Code != http.StatusBadRequest {
		t.Fatalf("empty command: %d", got.Code)
	}
	if got := request("admin", "initial-admin-password", `{"command":"echo ok","timeout_seconds":121}`); got.Code != http.StatusBadRequest {
		t.Fatalf("timeout: %d", got.Code)
	}
	hub.nodes["n"].info.TerminalExec = false
	if got := request("admin", "initial-admin-password", `{"command":"echo ok"}`); got.Code != http.StatusConflict {
		t.Fatalf("old Agent: %d", got.Code)
	}
	hub.nodes["n"].info.TerminalExec = true
	if err := accounts.setNodeAccess("manager1", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := request("manager1", "test-password-123", `{"command":"echo ok"}`); got.Code != http.StatusNotFound {
		t.Fatalf("hidden node terminal: %d", got.Code)
	}
}
