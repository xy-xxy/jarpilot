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

func TestSystemTimeAPIRequiresManagerAndForwardsBrowserClock(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actions []string
	conn.writeFn = func(m *proto.Message) error {
		actions = append(actions, m.Action)
		if m.Action == proto.ActionSystemTimeSet {
			var p proto.SystemTimePayload
			if err := json.Unmarshal(m.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.ClientUTCMS != 1793000000000 || p.TimeZone != "Asia/Shanghai" || p.EstimatedOneWayMS != 37 {
				t.Fatalf("payload %+v", p)
			}
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"utc_ms":1793000000000,"time_zone":"Asia/Shanghai"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", SystemTime: true}, conn: conn}
	cfg := &Config{ListenAddr: "127.0.0.1:7700", Token: "token", UIPassword: "admin-pass", ViewerPassword: "view-pass"}
	h := NewHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil))
	call := func(method, pass, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/nodes/n/system-time", strings.NewReader(body))
		r.SetBasicAuth("user", pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := call(http.MethodGet, "view-pass", ""); got.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", got.Code)
	}
	if got := call(http.MethodGet, "admin-pass", ""); got.Code != http.StatusOK {
		t.Fatalf("get: %d %s", got.Code, got.Body.String())
	}
	if got := call(http.MethodPost, "admin-pass", `{"client_utc_ms":1793000000000,"time_zone":"Asia/Shanghai","estimated_one_way_ms":37}`); got.Code != http.StatusOK {
		t.Fatalf("post: %d %s", got.Code, got.Body.String())
	}
	if len(actions) != 2 || actions[0] != proto.ActionSystemTimeGet || actions[1] != proto.ActionSystemTimeSet {
		t.Fatalf("actions %v", actions)
	}
	if roleMayMutate("operator", http.MethodPost, "/api/nodes/n/system-time") || roleMayMutate("developer", http.MethodPost, "/api/nodes/n/system-time") {
		t.Fatal("role boundary")
	}
	hub.nodes["n"].info.SystemTime = false
	if got := call(http.MethodGet, "admin-pass", ""); got.Code != http.StatusConflict {
		t.Fatalf("old Agent: %d", got.Code)
	}
}
