package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestDependencyConfigurationRequiresNewAgent(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	calls := 0
	conn.writeFn = func(msg *proto.Message) error {
		calls++
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		delete(conn.pending, msg.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", ExistingServices: true}, conn: conn}
	h := NewHandler(hub, &Config{Token: "token", UIPassword: "admin-password"}, paths, nil)
	request := func(method, route, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.SetBasicAuth("admin", "admin-password")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct{ method, route, body string }{
		{http.MethodPost, "/api/nodes/n/services", `{"name":"A","depends_on":["B"]}`},
		{http.MethodPut, "/api/nodes/n/services/A", `{"name":"A","depends_on":["B"]}`},
		{http.MethodPost, "/api/nodes/n/existing-service", `{"spec":{"name":"A","depends_on":["B"]}}`},
		{http.MethodPost, "/api/nodes/n/services", `{"name":"A","web_dir_notes":{"/web/dist":"官网首页"}}`},
		{http.MethodPut, "/api/nodes/n/services/A", `{"name":"A","web_dir_notes":{"/web/dist":"官网首页"}}`},
		{http.MethodPost, "/api/nodes/n/existing-service", `{"spec":{"name":"A","web_dir_notes":{"/web/dist":"官网首页"}}}`},
	} {
		if w := request(tc.method, tc.route, tc.body); w.Code != http.StatusBadRequest || calls != 0 {
			t.Fatalf("old Agent silently accepted dependencies: %s %s: %d %s, calls=%d", tc.method, tc.route, w.Code, w.Body.String(), calls)
		}
	}
	hub.nodes["n"].info.StartDependencies = true
	if w := request(http.MethodPost, "/api/nodes/n/services", `{"name":"A","depends_on":["B"]}`); w.Code != http.StatusOK || calls < 1 {
		t.Fatalf("new Agent rejected dependencies: %d %s, calls=%d", w.Code, w.Body.String(), calls)
	}
	before := calls
	if w := request(http.MethodPut, "/api/nodes/n/services/A", `{"name":"A","web_dir_notes":{"/web/dist":"官网首页"}}`); w.Code != http.StatusBadRequest || calls != before {
		t.Fatalf("Agent without folder-note support accepted note: %d %s, calls=%d", w.Code, w.Body.String(), calls)
	}
	hub.nodes["n"].info.WebDirNotes = true
	if w := request(http.MethodPut, "/api/nodes/n/services/A", `{"name":"A","web_dir_notes":{"/web/dist":"官网首页"}}`); w.Code != http.StatusOK || calls <= before {
		t.Fatalf("new Agent rejected folder note: %d %s, calls=%d", w.Code, w.Body.String(), calls)
	}
}
