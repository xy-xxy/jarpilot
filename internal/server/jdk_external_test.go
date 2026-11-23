package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestExistingJDKRegistrationRequiresRoleAndRoutesToAgent(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "token", UIPassword: "admin-password-123"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.saveRole(roleDefinition{ID: "jdk_ops", Name: "JDK 运维", Base: "viewer", Menus: []string{"jdk"}, Actions: []string{"jdk.manage"}}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("jdkuser", "jdk_ops", "jdk-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("jdkuser", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("vieweruser", "viewer", "viewer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("vieweruser", true, nil); err != nil {
		t.Fatal(err)
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actions []string
	conn.writeFn = func(m *proto.Message) error {
		actions = append(actions, m.Action)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", JdkRegister: true}, conn: conn}
	handler := newHandler(hub, cfg, paths, nil, accounts)
	request := func(user, pass, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.example"+path, strings.NewReader(body))
		r.SetBasicAuth(user, pass)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	path := "/api/nodes/n/jdks/register"
	body := `{"name":"bisheng25","path":"/opt/JavaProject/his/bisheng-jdk-25.0.4"}`
	if w := request("vieweruser", "viewer-password-123", http.MethodPost, path, body); w.Code != http.StatusForbidden {
		t.Fatalf("viewer registered JDK: %d", w.Code)
	}
	if w := request("jdkuser", "jdk-password-123", http.MethodPost, path, body); w.Code != http.StatusOK {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	if w := request("jdkuser", "jdk-password-123", http.MethodDelete, "/api/nodes/n/jdks/bisheng25/registration", ""); w.Code != http.StatusOK {
		t.Fatalf("unregister: %d %s", w.Code, w.Body.String())
	}
	if len(actions) != 2 || actions[0] != proto.ActionJdkRegister || actions[1] != proto.ActionJdkUnregister {
		t.Fatalf("wrong agent actions: %v", actions)
	}
}
