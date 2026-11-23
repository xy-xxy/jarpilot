package server

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"jarpilot/internal/proto"
)

func TestRelayReadPrefetchesForSmallConsumers(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	want := bytes.Repeat([]byte("r"), 128*1024)
	reads := 0
	conn.writeFn = func(message *proto.Message) error {
		if message.Action != proto.ActionRelayRead {
			t.Errorf("action=%s", message.Action)
		}
		var request proto.RelayPayload
		if err := json.Unmarshal(message.Payload, &request); err != nil {
			return err
		}
		if request.Max != len(want) {
			t.Errorf("relay requested %d bytes, want %d", request.Max, len(want))
		}
		reads++
		data, _ := json.Marshal(proto.RelayReadResult{Data: want, EOF: true})
		conn.pendingMu.Lock()
		waiter := conn.pending[message.ID]
		delete(conn.pending, message.ID)
		conn.pendingMu.Unlock()
		waiter <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["jump"] = &nodeEntry{info: proto.NodeInfo{ID: "jump"}, conn: conn}
	reader := &relayTunnelConn{hub: hub, via: "jump", id: "relay"}
	got := make([]byte, 0, len(want))
	buf := make([]byte, 4096)
	for len(got) < len(want) {
		n, err := reader.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, buf[:n]...)
	}
	if !bytes.Equal(got, want) || reads != 1 {
		t.Fatalf("prefetch changed bytes or made %d RPCs", reads)
	}
	if n, err := reader.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("EOF after prefetched bytes: n=%d err=%v", n, err)
	}
}
