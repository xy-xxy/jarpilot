package server

import (
	"bytes"
	"encoding/json"
	"io"
	"math/rand"
	"sort"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// fakeRelayAgent answers relay RPCs asynchronously with random latency, so
// sequenced requests complete out of order like they can on a real Agent.
type fakeRelayAgent struct {
	t           *testing.T
	conn        *agentConn
	mu          sync.Mutex
	writes      []proto.RelayPayload
	inflight    int
	maxInflight int
	readSource  []byte
	idle        bool // reads return no data, like an idle TCP stream
	readSeqs    []uint64
	maxPolls    int
	polls       int
}

func newFakeRelayAgent(t *testing.T, hub *Hub, pipeline bool) *fakeRelayAgent {
	agent := &fakeRelayAgent{t: t, conn: &agentConn{pending: map[string]chan *proto.Message{}}}
	agent.conn.writeFn = agent.handle
	hub.nodes["jump"] = &nodeEntry{info: proto.NodeInfo{ID: "jump", RelayPipeline: pipeline}, conn: agent.conn}
	return agent
}

func (a *fakeRelayAgent) reply(id string, data any) {
	raw, _ := json.Marshal(data)
	a.conn.pendingMu.Lock()
	waiter := a.conn.pending[id]
	delete(a.conn.pending, id)
	a.conn.pendingMu.Unlock()
	if waiter != nil {
		waiter <- &proto.Message{OK: true, Data: raw}
	}
}

func (a *fakeRelayAgent) handle(message *proto.Message) error {
	var request proto.RelayPayload
	if err := json.Unmarshal(message.Payload, &request); err != nil {
		return err
	}
	switch message.Action {
	case proto.ActionRelayClose:
		go a.reply(message.ID, map[string]bool{"closed": true})
	case proto.ActionRelayWrite:
		a.mu.Lock()
		a.writes = append(a.writes, request)
		a.inflight++
		if a.inflight > a.maxInflight {
			a.maxInflight = a.inflight
		}
		a.mu.Unlock()
		go func() {
			time.Sleep(time.Duration(rand.Intn(10)+10) * time.Millisecond)
			a.mu.Lock()
			a.inflight--
			a.mu.Unlock()
			a.reply(message.ID, map[string]bool{"written": true})
		}()
	case proto.ActionRelayRead:
		a.mu.Lock()
		a.polls++
		if a.polls > a.maxPolls {
			a.maxPolls = a.polls
		}
		a.readSeqs = append(a.readSeqs, request.Seq)
		a.mu.Unlock()
		go func() {
			time.Sleep(time.Duration(rand.Intn(10)+10) * time.Millisecond)
			a.mu.Lock()
			a.polls--
			// Serve by sequence number: poll N gets the N-th slice of the source.
			start := int(request.Seq-1) * request.Max
			result := proto.RelayReadResult{}
			if a.idle {
				// no data
			} else if start >= len(a.readSource) {
				result.EOF = true
			} else {
				end := start + request.Max
				if end >= len(a.readSource) {
					end = len(a.readSource)
				}
				result.Data = a.readSource[start:end]
			}
			a.mu.Unlock()
			a.reply(message.ID, result)
		}()
	}
	return nil
}

func writeInSmallPieces(t *testing.T, conn *relayTunnelConn, data []byte) {
	t.Helper()
	for offset := 0; offset < len(data); {
		// Alternate tiny "record header" writes with larger bodies.
		size := 4
		if (offset/4)%2 == 1 {
			size = 3000
		}
		if offset+size > len(data) {
			size = len(data) - offset
		}
		if n, err := conn.Write(data[offset : offset+size]); err != nil || n != size {
			t.Fatalf("Write = %d, %v", n, err)
		}
		offset += size
	}
}

func waitRelayFlushed(t *testing.T, conn *relayTunnelConn) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn.mu.Lock()
		idle := len(conn.wbuf) == 0 && conn.inflight == 0 && !conn.sending
		conn.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("relay writes were not flushed")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRelayLegacyWritesCoalesceWithoutSequence(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	agent := newFakeRelayAgent(t, hub, false)
	conn := &relayTunnelConn{hub: hub, via: "jump", id: "relay"}
	want := bytes.Repeat([]byte("0123456789abcdef"), 40*1024)
	writeInSmallPieces(t, conn, want)
	waitRelayFlushed(t, conn)
	var got []byte
	for _, write := range agent.writes {
		if write.Seq != 0 {
			t.Fatalf("legacy Agent received sequence %d", write.Seq)
		}
		if len(write.Data) > relayLegacyWriteChunk {
			t.Fatalf("legacy write of %d bytes exceeds old Agent limit", len(write.Data))
		}
		got = append(got, write.Data...)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("legacy relay changed stream bytes")
	}
	if agent.maxInflight != 1 {
		t.Fatalf("legacy relay had %d writes in flight", agent.maxInflight)
	}
	pieces := 0
	for offset := 0; offset < len(want); offset += 4 {
		pieces++
	}
	if len(agent.writes) >= pieces/4 {
		t.Fatalf("%d small writes produced %d relay RPCs; expected coalescing", pieces, len(agent.writes))
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRelayPipelineWritesOverlapAndKeepOrder(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	agent := newFakeRelayAgent(t, hub, true)
	conn := &relayTunnelConn{hub: hub, via: "jump", id: "relay", pipeline: true}
	want := make([]byte, 6<<20)
	rand.New(rand.NewSource(1)).Read(want)
	for offset := 0; offset < len(want); offset += 1 << 20 {
		if _, err := conn.Write(want[offset : offset+1<<20]); err != nil {
			t.Fatal(err)
		}
	}
	waitRelayFlushed(t, conn)
	writes := append([]proto.RelayPayload(nil), agent.writes...)
	sort.Slice(writes, func(i, j int) bool { return writes[i].Seq < writes[j].Seq })
	var got []byte
	for i, write := range writes {
		if write.Seq != uint64(i+1) {
			t.Fatalf("write %d has sequence %d", i, write.Seq)
		}
		if len(write.Data) > proto.RelayPipelineChunk {
			t.Fatalf("pipelined write of %d bytes exceeds chunk limit", len(write.Data))
		}
		got = append(got, write.Data...)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("pipelined relay changed stream bytes")
	}
	if agent.maxInflight < 2 || agent.maxInflight > relayPipelineWindow {
		t.Fatalf("pipelined relay had %d writes in flight, want 2..%d", agent.maxInflight, relayPipelineWindow)
	}
}

func TestRelayPipelineReadsAheadInOrder(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	agent := newFakeRelayAgent(t, hub, true)
	agent.readSource = make([]byte, 3*proto.RelayPipelineChunk+12345)
	rand.New(rand.NewSource(2)).Read(agent.readSource)
	conn := &relayTunnelConn{hub: hub, via: "jump", id: "relay", pipeline: true}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, agent.readSource) {
		t.Fatalf("read %d bytes, want %d identical bytes", len(got), len(agent.readSource))
	}
	// Read-ahead polls may still be in flight after EOF; inspect under the lock.
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if agent.maxPolls < 2 {
		t.Fatalf("read polls in flight = %d, want read-ahead", agent.maxPolls)
	}
	seqs := append([]uint64(nil), agent.readSeqs...)
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for i, seq := range seqs {
		if seq != uint64(i+1) {
			t.Fatalf("read sequences %v are not contiguous", agent.readSeqs)
		}
	}
}

func TestRelayWriteAfterCloseFails(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	newFakeRelayAgent(t, hub, true)
	conn := &relayTunnelConn{hub: hub, via: "jump", id: "relay", pipeline: true}
	if _, err := conn.Write([]byte("pending")); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("late")); err == nil {
		t.Fatal("write after close succeeded")
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("read after close succeeded")
	}
}

func TestRelayPipelineKeepsOnePollWhileIdle(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	agent := newFakeRelayAgent(t, hub, true)
	agent.idle = true
	conn := &relayTunnelConn{hub: hub, via: "jump", id: "relay", pipeline: true}
	_ = conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	if _, err := conn.Read(make([]byte, 16)); err == nil {
		t.Fatal("idle read returned data")
	}
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if agent.maxPolls != 1 || len(agent.readSeqs) < 2 {
		t.Fatalf("idle stream had %d polls in flight over %d polls; want one at a time", agent.maxPolls, len(agent.readSeqs))
	}
}
