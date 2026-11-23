package server

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"jarpilot/internal/proto"
)

func TestAgentUpgradeFormatAndOldAgentArchiveGuard(t *testing.T) {
	for _, test := range []struct{ name, want string }{{"agent.exe", ""}, {"agent.zip", "zip"}, {"agent.tar.gz", "tgz"}, {"agent.tgz", "tgz"}, {"agent.exe.gz", "gzip"}} {
		if got := agentUpgradeFormat(test.name); got != test.want {
			t.Fatalf("%s format=%s", test.name, got)
		}
	}
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "token", UIPassword: "admin-password-123"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", PreserveUpgrade: true}, conn: &agentConn{}}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", "agent.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write([]byte("archive"))
	_ = writer.Close()
	r := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/agent", &body)
	r.SetBasicAuth("admin", cfg.UIPassword)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	NewHandler(hub, cfg, paths, nil).ServeHTTP(w, r)
	if w.Code != http.StatusConflict || hub.nodeUpgrading("n") {
		t.Fatalf("old Agent archive guard failed: %d %s", w.Code, w.Body.String())
	}
}
