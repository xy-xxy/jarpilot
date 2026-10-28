package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestJdkCertUploadChecksRoleAndForwardsCRT(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}, localHost: "127.0.0.1"}
	var seen []proto.JdkCertImportPayload
	conn.writeFn = func(m *proto.Message) error {
		if m.Action != proto.ActionJdkCertImport {
			t.Fatalf("action %s", m.Action)
		}
		var p proto.JdkCertImportPayload
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			t.Fatal(err)
		}
		seen = append(seen, p)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", JdkCertImport: true, ControlFiles: true}, conn: conn}
	cfg := &Config{ListenAddr: "127.0.0.1:7700", Token: "token", UIPassword: "admin-pass", ViewerPassword: "view-pass"}
	h := NewHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil))
	request := func(pass string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("alias", "company-ca")
		_ = form.WriteField("store_password", "private-password")
		file, _ := form.CreateFormFile("file", "certificate.bin")
		_, _ = file.Write([]byte("certificate bytes"))
		_ = form.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/jdks/jdk17/certs", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.SetBasicAuth("user", pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := request("view-pass"); got.Code != http.StatusForbidden {
		t.Fatalf("viewer %d: %s", got.Code, got.Body.String())
	}
	if got := request("admin-pass"); got.Code != http.StatusOK {
		t.Fatalf("admin %d: %s", got.Code, got.Body.String())
	}
	if len(seen) != 1 || seen[0].Name != "jdk17" || seen[0].Alias != "company-ca" || seen[0].StorePassword != "private-password" || seen[0].TransferID == "" || !strings.HasSuffix(seen[0].FileID, ".bin") {
		t.Fatalf("Agent payloads: %+v", seen)
	}
	if roleMayMutate("operator", http.MethodPost, "/api/nodes/n/jdks/jdk17/certs") {
		t.Fatal("operator could import JDK certificate")
	}
	hub.nodes["n"].info.JdkCertImport = false
	if got := request("admin-pass"); got.Code != http.StatusConflict {
		t.Fatalf("old Agent %d: %s", got.Code, got.Body.String())
	}
}
