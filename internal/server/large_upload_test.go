package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"jarpilot/internal/proto"
)

func TestLargeServicePackageUploadsBypassOrdinaryBodyLimit(t *testing.T) {
	for _, tc := range []struct {
		path, filename, action string
		fields                 map[string]string
	}{
		{"/api/nodes/n/nacos", "nacos-server.zip", proto.ActionNacosInstall, map[string]string{"name": "nacos", "major": "3", "port": "8848", "memory_mb": "512"}},
		{"/api/nodes/n/binary-service", "redis-server", proto.ActionBinaryServiceInstall, map[string]string{"name": "redis", "kind": "redis", "bind": "127.0.0.1", "port": "6379"}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			paths := NewPaths(t.TempDir())
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			cfg := &Config{Token: "agent-token", UIPassword: "admin-password"}
			hub := NewHub(cfg.Token, paths.NodesFile())
			conn := &agentConn{pending: map[string]chan *proto.Message{}}
			var gotAction string
			var gotPayload json.RawMessage
			conn.writeFn = func(msg *proto.Message) error {
				if msg.Action == tc.action {
					gotAction, gotPayload = msg.Action, msg.Payload
				}
				conn.pendingMu.Lock()
				ch := conn.pending[msg.ID]
				delete(conn.pending, msg.ID)
				conn.pendingMu.Unlock()
				ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"installed"}`)}
				return nil
			}
			hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", NacosInstall: true, BinaryServiceInstall: true}, conn: conn}
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for key, value := range tc.fields {
				if err := writer.WriteField(key, value); err != nil {
					t.Fatal(err)
				}
			}
			file, err := writer.CreateFormFile("file", tc.filename)
			if err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte("x"), maxRequestBodySize+1)
			if _, err := file.Write(payload); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "http://console.example"+tc.path, &body)
			r.SetBasicAuth("admin", cfg.UIPassword)
			r.Header.Set("Content-Type", writer.FormDataContentType())
			w := httptest.NewRecorder()
			NewHandler(hub, cfg, paths, nil).ServeHTTP(w, r)
			if w.Code != http.StatusOK || gotAction != tc.action {
				t.Fatalf("upload status=%d action=%q body=%s", w.Code, gotAction, w.Body.String())
			}
			var transferred struct {
				Size int64 `json:"size"`
			}
			if err := json.Unmarshal(gotPayload, &transferred); err != nil || transferred.Size != int64(len(payload)) {
				t.Fatalf("wrong transferred payload size: %+v %v", transferred, err)
			}
		})
	}
}
