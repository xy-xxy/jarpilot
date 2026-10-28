package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestRunningNginxDiscoveryIsReadOnly(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", filepath.Join(paths.Base, "nodes.json"))
	called := make(chan string, 1)
	conn := &agentConn{pending: make(map[string]chan *proto.Message)}
	conn.writeFn = func(m *proto.Message) error {
		called <- m.Action
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"processes":[{"pid":123,"bin":"/usr/sbin/nginx"}]}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n"}, conn: conn}
	h := NewHandler(hub, &Config{UIPassword: "admin", ViewerPassword: "viewer"}, paths, nil)
	r := httptest.NewRequest(http.MethodGet, "/api/nodes/n/nginx/discover", nil)
	r.SetBasicAuth("viewer", "viewer")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("discovery route failed: %d %s", w.Code, w.Body.String())
	}
	select {
	case action := <-called:
		if action != proto.ActionNginxDiscover {
			t.Fatalf("wrong action: %s", action)
		}
	case <-time.After(time.Second):
		t.Fatal("discovery did not reach Agent")
	}
	var result struct {
		Processes []struct {
			PID int `json:"pid"`
		} `json:"processes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Processes) != 1 || result.Processes[0].PID != 123 {
		t.Fatalf("response: %s, %v", w.Body.String(), err)
	}
}
