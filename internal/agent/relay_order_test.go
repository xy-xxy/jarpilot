package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"math/rand"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestRelaySequencedWritesApplyInOrder(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	connector := &Connector{relays: map[string]net.Conn{"r": local}}
	const chunks = 16
	want := make([]byte, chunks*proto.RelayPipelineChunk)
	rand.New(rand.NewSource(3)).Read(want)
	received := make(chan []byte, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(remote, int64(len(want))))
		received <- data
	}()
	var wg sync.WaitGroup
	errs := make(chan error, chunks)
	// Dispatch in reverse order to force the Agent to wait for earlier sequences.
	for i := chunks - 1; i >= 0; i-- {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload, _ := json.Marshal(proto.RelayPayload{ID: "r", Seq: uint64(i + 1), Data: want[i*proto.RelayPipelineChunk : (i+1)*proto.RelayPipelineChunk]})
			if _, err := connector.handleRelay(proto.ActionRelayWrite, payload); err != nil {
				errs <- err
			}
		}(i)
		time.Sleep(time.Millisecond)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if !bytes.Equal(got, want) {
			t.Fatal("sequenced writes reached the target out of order")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("target did not receive all relay data")
	}
}

func TestRelayLargeWriteRequiresSequence(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	connector := &Connector{relays: map[string]net.Conn{"r": local}}
	payload, _ := json.Marshal(proto.RelayPayload{ID: "r", Data: make([]byte, 64*1024+1)})
	if _, err := connector.handleRelay(proto.ActionRelayWrite, payload); err == nil {
		t.Fatal("unsequenced write above the legacy limit was accepted")
	}
}

func TestRelayCloseReleasesWaitingSequence(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	connector := &Connector{relays: map[string]net.Conn{"r": local}}
	done := make(chan error, 1)
	go func() {
		payload, _ := json.Marshal(proto.RelayPayload{ID: "r", Seq: 2, Data: []byte("x")})
		_, err := connector.handleRelay(proto.ActionRelayWrite, payload)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if conn := connector.takeRelay("r"); conn != nil {
		conn.Close()
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("write waiting for sequence 1 succeeded after close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("closing the relay did not release a waiting sequenced write")
	}
}

// A jump Agent keeps relaying while its own upgrade is pending, so downstream
// Agents and proxies do not drop during the binary download and handoff.
func TestRelayAllowedDuringPendingUpgrade(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	m := newHandoffManager(t)
	if err := m.BeginUpgradePending(); err != nil {
		t.Fatal(err)
	}
	defer m.EndUpgradePending()
	connector := &Connector{mgr: m, relays: map[string]net.Conn{"r": local}}
	go func() { _, _ = remote.Write([]byte("downstream")) }()
	payload, _ := json.Marshal(proto.RelayPayload{ID: "r", Max: 64, WaitMS: 1000})
	data, err := connector.handle(&proto.Message{Action: proto.ActionRelayRead, Payload: payload})
	if err != nil {
		t.Fatalf("relay read refused during pending upgrade: %v", err)
	}
	var result proto.RelayReadResult
	if json.Unmarshal(data, &result) != nil || string(result.Data) != "downstream" {
		t.Fatalf("relay read = %s", data)
	}
	if _, err := connector.handle(&proto.Message{Action: proto.ActionStart, Name: "app"}); err == nil || !strings.Contains(err.Error(), "交接") {
		t.Fatalf("service mutation during pending upgrade: %v", err)
	}
	open, _ := json.Marshal(proto.RelayPayload{ID: "new", Address: "127.0.0.1:1"})
	if _, err := connector.handle(&proto.Message{Action: proto.ActionRelayOpen, Payload: open}); err == nil || !strings.Contains(err.Error(), "交接") {
		t.Fatalf("new relay opened during pending upgrade: %v", err)
	}
}

// Queued sequenced reads on an idle relay must not run their long polls back
// to back: only the newest one waits, so none exceeds its turn timeout.
func TestRelayIdleSequencedReadsDoNotStack(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	connector := &Connector{relays: map[string]net.Conn{"r": local}}
	const wait = 600
	started := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for seq := uint64(1); seq <= 4; seq++ {
		wg.Add(1)
		go func(seq uint64) {
			defer wg.Done()
			payload, _ := json.Marshal(proto.RelayPayload{ID: "r", Seq: seq, Max: 1024, WaitMS: wait})
			data, err := connector.handleRelay(proto.ActionRelayRead, payload)
			var result proto.RelayReadResult
			if err == nil && (json.Unmarshal(data, &result) != nil || len(result.Data) != 0) {
				err = io.ErrUnexpectedEOF
			}
			if err != nil {
				errs <- err
			}
		}(seq)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 2*wait*time.Millisecond {
		t.Fatalf("4 idle reads took %v; long polls were stacked", elapsed)
	}
	go func() { _, _ = remote.Write([]byte("after-idle")) }()
	payload, _ := json.Marshal(proto.RelayPayload{ID: "r", Seq: 5, Max: 1024, WaitMS: 2000})
	data, err := connector.handleRelay(proto.ActionRelayRead, payload)
	var result proto.RelayReadResult
	if err != nil || json.Unmarshal(data, &result) != nil || string(result.Data) != "after-idle" {
		t.Fatalf("read after idle = %s, %v", data, err)
	}
}

func TestRelayTurnTimeoutClosesRelay(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	old := relayReadTurnTimeout
	relayReadTurnTimeout = 100 * time.Millisecond
	defer func() { relayReadTurnTimeout = old }()
	connector := &Connector{relays: map[string]net.Conn{"r": local}}
	payload, _ := json.Marshal(proto.RelayPayload{ID: "r", Seq: 2, Max: 16, WaitMS: 50})
	if _, err := connector.handleRelay(proto.ActionRelayRead, payload); err == nil {
		t.Fatal("read whose predecessor never arrived succeeded")
	}
	if connector.touchRelay("r") != nil {
		t.Fatal("relay stayed open with a wedged sequence")
	}
}
