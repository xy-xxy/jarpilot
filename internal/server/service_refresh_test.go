package server

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func TestFetchServicesUpdatesNodeCache(t *testing.T) {
	h := NewHub("tok", filepath.Join(t.TempDir(), "nodes.json"))
	conn := &agentConn{pending: make(map[string]chan *proto.Message)}
	conn.writeFn = func(m *proto.Message) error {
		if m.Action != proto.ActionList {
			t.Fatalf("unexpected action %q", m.Action)
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`[ {"name":"app","state":"running"} ]`)}
		return nil
	}
	h.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n"}, conn: conn, services: json.RawMessage(`[]`)}
	data, err := h.FetchServices("n")
	if err != nil || !json.Valid(data) {
		t.Fatalf("fetch services=%s err=%v", data, err)
	}
	view := h.Nodes()[0]
	if string(view.Services) != string(data) || view.LastSeen.IsZero() {
		t.Fatalf("node cache was not refreshed: %+v", view)
	}
}
