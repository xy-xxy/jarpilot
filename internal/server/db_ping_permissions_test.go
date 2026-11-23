package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestDatabaseMenuCanReadConnectionStatusWithoutManageAction(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "admin-password-123", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.saveRole(roleDefinition{ID: "db_view", Name: "数据库查看", Base: "viewer", Menus: []string{"database"}}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("reader", "db_view", "reader-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("reader", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("no_db", "viewer", "viewer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("no_db", true, nil); err != nil {
		t.Fatal(err)
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(m *proto.Message) error {
		if m.Action != proto.ActionDBPing {
			t.Fatalf("unexpected action %s", m.Action)
		}
		var p proto.DBNamePayload
		if err := json.Unmarshal(m.Payload, &p); err != nil || p.Name != "main" || p.Expected != "rev" {
			t.Fatalf("bad ping payload: %+v %v", p, err)
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"ok":true,"latency_ms":3}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n"}, conn: conn}
	handler := newHandler(hub, cfg, paths, nil, accounts)
	request := func(user, pass string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://console.example/api/nodes/n/db/main/ping?expected=rev", strings.NewReader(""))
		r.SetBasicAuth(user, pass)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request("reader", "reader-password-123"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("database viewer ping: %d %s", w.Code, w.Body.String())
	}
	if w := request("no_db", "viewer-password-123"); w.Code != http.StatusForbidden {
		t.Fatalf("hidden database menu ping: %d", w.Code)
	}
}
