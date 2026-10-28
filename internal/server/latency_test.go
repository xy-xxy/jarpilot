package server

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestLatencyProbeTracksCurrentConnection(t *testing.T) {
	h := NewHub("tok", filepath.Join(t.TempDir(), "nodes.json"))
	conn := &agentConn{pending: make(map[string]chan *proto.Message)}
	conn.writeFn = func(m *proto.Message) error {
		if m.Action != proto.ActionPing {
			t.Errorf("unexpected probe action %q", m.Action)
		}
		time.Sleep(3 * time.Millisecond)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{}`)}
		return nil
	}
	h.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", LatencyProbe: true}, conn: conn}
	h.measureLatency("n", conn)
	view := h.Nodes()[0]
	if !view.Online || !view.LatencyProbe || view.LatencyMs == nil || *view.LatencyMs < 1 || view.LatencyError {
		t.Fatalf("successful latency probe was not exposed: %+v", view)
	}
	conn.writeFn = func(*proto.Message) error { return errors.New("connection failed") }
	h.measureLatency("n", conn)
	view = h.Nodes()[0]
	if view.LatencyMs != nil || !view.LatencyError {
		t.Fatalf("failed latency probe kept stale value: %+v", view)
	}
	replacement := &agentConn{}
	h.mu.Lock()
	h.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", LatencyProbe: true}, conn: replacement}
	h.mu.Unlock()
	h.measureLatency("n", conn)
	view = h.Nodes()[0]
	if view.LatencyError || view.LatencyMs != nil {
		t.Fatalf("old connection overwrote replacement latency: %+v", view)
	}
}
