package server

import (
	"encoding/json"
	"io"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// A file chunk that cannot be written yet, on a full link, does not hold up
// the Agent's replies to the page's other requests: they are read and handed
// over meanwhile.
func TestFileChunksDoNotHoldUpReplies(t *testing.T) {
	h := NewHub("t", t.TempDir()+"/nodes.json")
	release := make(chan struct{})
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		if m.Type == proto.TypeFileResponse {
			<-release
		}
		return nil
	}
	reply := make(chan *proto.Message, 1)
	conn.pending["call-1"] = reply
	messages := make(chan *proto.Message, 2)
	messages <- &proto.Message{Type: proto.TypeFileRequest, ID: "chunk-1", Payload: json.RawMessage(`{}`)}
	messages <- &proto.Message{Type: proto.TypeResp, ID: "call-1", OK: true}
	done := make(chan struct{})
	go func() {
		h.dispatchLoop("n", conn, func() (*proto.Message, error) {
			m, ok := <-messages
			if !ok {
				return nil, io.EOF
			}
			return m, nil
		})
		close(done)
	}()
	select {
	case <-reply:
	case <-time.After(2 * time.Second):
		t.Fatal("the reply waited for the file chunk to be written")
	}
	close(release)
	close(messages)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch did not end")
	}
}
