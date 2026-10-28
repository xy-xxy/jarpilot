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

func TestMachineEnvAPIRequiresRoleAndAgentCapability(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actions []string
	conn.writeFn = func(m *proto.Message) error {
		actions = append(actions, m.Action)
		if m.Action == proto.ActionMachineEnvSet {
			var p struct {
				Values map[string]string `json:"values"`
			}
			if err := json.Unmarshal(m.Payload, &p); err != nil || p.Values["APP_PROFILE"] != "prod" {
				t.Fatalf("wrong Agent payload: %s %v", m.Payload, err)
			}
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"values":{"APP_PROFILE":"prod"},"revision":"new"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", MachineEnv: true}, conn: conn}
	cfg := &Config{ListenAddr: "127.0.0.1:7700", Token: "token", UIPassword: "admin-pass", ViewerPassword: "view-pass"}
	h := NewHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil))
	call := func(method, pass, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/nodes/n/machine-env", strings.NewReader(body))
		r.SetBasicAuth("user", pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := call(http.MethodGet, "view-pass", ""); got.Code != http.StatusForbidden {
		t.Fatalf("viewer read status %d", got.Code)
	}
	if got := call(http.MethodGet, "admin-pass", ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "APP_PROFILE") {
		t.Fatalf("admin read: %d %s", got.Code, got.Body.String())
	}
	if got := call(http.MethodPut, "admin-pass", `{"values":{"APP_PROFILE":"prod"},"expected":"old"}`); got.Code != http.StatusOK {
		t.Fatalf("admin save: %d %s", got.Code, got.Body.String())
	}
	if len(actions) != 2 || actions[0] != proto.ActionMachineEnvGet || actions[1] != proto.ActionMachineEnvSet {
		t.Fatalf("Agent actions: %v", actions)
	}
	if !roleMayMutate("operator", http.MethodPut, "/api/nodes/n/machine-env") || roleMayMutate("developer", http.MethodPut, "/api/nodes/n/machine-env") {
		t.Fatal("machine environment permission boundary is wrong")
	}
	hub.nodes["n"].info.MachineEnv = false
	if got := call(http.MethodGet, "admin-pass", ""); got.Code != http.StatusConflict {
		t.Fatalf("old Agent read status %d", got.Code)
	}
}
