package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestExistingServiceAPIRequiresAdminAndCapability(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "tok", UIPassword: "admin", ViewerPassword: "viewer"}
	hub := NewHub("tok", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actions []string
	conn.writeFn = func(m *proto.Message) error {
		actions = append(actions, m.Action)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		data := json.RawMessage(`{"result":"ok"}`)
		if m.Action == proto.ActionListJavaProcesses {
			data = json.RawMessage(`[{"pid":123,"name":"java.exe"}]`)
		}
		ch <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{conn: conn, info: proto.NodeInfo{ExistingServices: true}}
	h := NewHandler(hub, cfg, paths, nil)
	for _, tc := range []struct {
		pass string
		want int
	}{{"viewer", 403}, {"", 401}, {"admin", 200}} {
		r := httptest.NewRequest(http.MethodGet, "/api/nodes/n/existing-service/processes", nil)
		if tc.pass != "" {
			r.SetBasicAuth("u", tc.pass)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("list processes %q: %d %s", tc.pass, w.Code, w.Body.String())
		}
		if tc.want == 200 && (!strings.Contains(w.Body.String(), `"pid":123`) || actions[len(actions)-1] != proto.ActionListJavaProcesses) {
			t.Fatalf("process list was not forwarded: %s", w.Body.String())
		}
	}
	for _, path := range []string{"/api/nodes/n/existing-service", "/api/nodes/n/existing-service/inspect"} {
		for _, tc := range []struct {
			pass, origin string
			want         int
		}{{"viewer", "", 403}, {"", "", 401}, {"admin", "https://bad.example", 403}, {"admin", "", 200}} {
			r := httptest.NewRequest(http.MethodPost, "http://console.example"+path, strings.NewReader(`{"pid":123}`))
			r.SetBasicAuth("u", tc.pass)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			before := len(actions)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("%s %s HTTP %d: %s", path, tc.pass, w.Code, w.Body.String())
			}
			if tc.want != 200 && len(actions) != before {
				t.Fatal("unauthorized process operation reached agent")
			}
		}
	}
	hub.nodes["n"].info.ExistingServices = false
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/existing-service", strings.NewReader(`{}`))
	r.SetBasicAuth("u", "admin")
	w := httptest.NewRecorder()
	before := len(actions)
	h.ServeHTTP(w, r)
	if w.Code != 400 || len(actions) != before {
		t.Fatal("legacy agent was instructed to adopt")
	}
	r = httptest.NewRequest(http.MethodPost, "/api/nodes/n/agent", strings.NewReader(`{}`))
	r.SetBasicAuth("u", "admin")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "维护") || len(actions) != before {
		t.Fatal("legacy agent upgrade was allowed to stop business")
	}
}
