package agent

import (
	"bytes"
	"encoding/json"
	"net"
	"testing"

	"jarpilot/internal/proto"
)

func TestRelayReadAllowsLargerWebResponseChunk(t *testing.T) {
	reader, writer := net.Pipe()
	defer reader.Close()
	defer writer.Close()
	connector := &Connector{relays: map[string]net.Conn{"web": reader}}
	want := bytes.Repeat([]byte("w"), 128*1024)
	written := make(chan error, 1)
	go func() { _, err := writer.Write(want); written <- err }()
	payload, _ := json.Marshal(proto.RelayPayload{ID: "web", Max: len(want), WaitMS: 1000})
	data, err := connector.handleRelay(proto.ActionRelayRead, payload)
	if err != nil {
		t.Fatal(err)
	}
	var result proto.RelayReadResult
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(result.Data, want) {
		t.Fatalf("relay read %d bytes, want %d", len(result.Data), len(want))
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
}
