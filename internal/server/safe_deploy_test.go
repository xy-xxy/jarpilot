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

func TestBatchJarDeploymentStopsAfterCanaryFailure(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("tok", paths.NodesFile())
	calls := map[string]int{}
	for _, id := range []string{"first", "second"} {
		id := id
		conn := &agentConn{pending: make(map[string]chan *proto.Message)}
		conn.writeFn = func(m *proto.Message) error {
			calls[id]++
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			ch <- &proto.Message{OK: false, Error: "新 JAR 验收失败；已自动回滚"}
			return nil
		}
		hub.nodes[id] = &nodeEntry{info: proto.NodeInfo{ID: id, Name: id, SafeDeploy: true}, conn: conn}
	}
	h := NewHandler(hub, &Config{UIPassword: "admin-secret"}, paths, nil)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("targets", "second"); err != nil {
		t.Fatal(err)
	}
	file, err := mw.CreateFormFile("file", "app.jar")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("new jar")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/first/services/app/jar?restart=1", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.SetBasicAuth("admin", "admin-secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var result struct {
		Results []struct {
			OK      bool `json:"ok"`
			Skipped bool `json:"skipped"`
		} `json:"results"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Results) != 2 || result.Results[0].OK || !result.Results[1].Skipped {
		t.Fatalf("batch failure result=%d %s", w.Code, w.Body.String())
	}
	if calls["first"] != 1 || calls["second"] != 0 {
		t.Fatalf("later node received deployment after failure: %+v", calls)
	}
}
