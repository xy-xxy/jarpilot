package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestControlFileGrants(t *testing.T) {
	dir := t.TempDir()
	id := "0123456789abcdef.bin"
	contents := bytes.Repeat([]byte("abcdef"), 100000)
	if err := os.WriteFile(filepath.Join(dir, id), contents, 0o600); err != nil {
		t.Fatal(err)
	}
	ac := &agentConn{}
	var transferred int64
	token, cleanup, err := ac.allowFile(dir, id, int64(len(contents)), time.Minute, func(bytes int64) { transferred = bytes })
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ac.setFileChunkLimit(token, proto.AgentUpgradeChunkSize)
	request := func(conn *agentConn, transfer, file string, offset int64) *proto.Message {
		data, _ := json.Marshal(proto.FileChunkRequest{TransferID: transfer, FileID: file, Offset: offset})
		return conn.fileResponse(&proto.Message{ID: "1", Payload: data})
	}
	var got []byte
	for offset := int64(0); ; {
		r := request(ac, token, id, offset)
		if !r.OK {
			t.Fatal(r.Error)
		}
		var chunk proto.FileChunk
		if err := json.Unmarshal(r.Data, &chunk); err != nil {
			t.Fatal(err)
		}
		if chunk.Offset != offset || int64(len(chunk.Data)) > proto.AgentUpgradeChunkSize {
			t.Fatalf("bad chunk: offset=%d size=%d", chunk.Offset, len(chunk.Data))
		}
		got = append(got, chunk.Data...)
		offset += int64(len(chunk.Data))
		if chunk.EOF {
			break
		}
	}
	if !bytes.Equal(got, contents) {
		t.Fatal("file contents changed")
	}
	if transferred != int64(len(contents)) {
		t.Fatalf("file progress stopped at %d/%d", transferred, len(contents))
	}
	for _, tc := range []struct {
		name        string
		conn        *agentConn
		token, file string
		offset      int64
	}{
		{"other connection", &agentConn{}, token, id, 0},
		{"other operation", ac, "other", id, 0},
		{"other file", ac, token, "fedcba9876543210.bin", 0},
		{"negative offset", ac, token, id, -1},
		{"past end", ac, token, id, int64(len(contents)) + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if request(tc.conn, tc.token, tc.file, tc.offset).OK {
				t.Fatal("unauthorized read accepted")
			}
		})
	}
	cleanup()
	if request(ac, token, id, 0).OK {
		t.Fatal("read after completion accepted")
	}
	token, cleanup, err = ac.allowFile(dir, id, int64(len(contents)), -time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if request(ac, token, id, 0).OK {
		t.Fatal("expired read accepted")
	}
	cleanup()
	token, cleanup, err = ac.allowFile(dir, id, int64(len(contents)), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ac.closeFiles()
	if request(ac, token, id, 0).OK {
		t.Fatal("read after disconnect accepted")
	}
	if _, _, err := ac.allowFile(dir, id, int64(len(contents)), time.Minute); err == nil {
		t.Fatal("closed connection accepted grant")
	}
}

func TestUpgradeFileResponsesGetLongerWriteDeadline(t *testing.T) {
	if controlWriteTimeout(&proto.Message{Type: proto.TypeFileResponse}) != 2*time.Minute {
		t.Fatal("file response deadline too short")
	}
	if controlWriteTimeout(&proto.Message{Type: proto.TypeResp}) != 10*time.Second {
		t.Fatal("ordinary response deadline changed")
	}
}

func TestLegacyForwardUploadRequiresUpgrade(t *testing.T) {
	a := &apiServer{cfg: &Config{}, hub: &Hub{nodes: map[string]*nodeEntry{"n": {conn: &agentConn{localHost: "127.0.0.1"}}}}}
	if _, err := a.callFile("n", proto.ActionPutFile, "app", proto.PutFilePayload{}, time.Second); err == nil {
		t.Fatal("legacy agent must get an upgrade error before any download")
	}
}
