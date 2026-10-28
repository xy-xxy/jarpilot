package server

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestBackupNoteAPIRequiresRoleCapabilityAndValidSelection(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", filepath.Join(paths.Base, "nodes.json"))
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n"}, conn: &agentConn{}}
	h := NewHandler(hub, &Config{Token: "token", UIPassword: "admin-password", ViewerPassword: "viewer-password"}, paths, nil)
	request := func(role, path, body string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if role == "admin" {
			r.SetBasicAuth("admin", "admin-password")
		} else {
			r.SetBasicAuth("viewer", "viewer-password")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	path := "/api/nodes/n/services/app/backups/note"
	valid := `{"file":"20261019-120000.jar","note":"release"}`
	if got := request("viewer", path, valid); got != http.StatusForbidden {
		t.Fatalf("viewer status = %d", got)
	}
	if got := request("admin", path, valid); got != http.StatusBadRequest {
		t.Fatalf("old Agent status = %d", got)
	}
	hub.nodes["n"].info.BackupNotes = true
	if got := request("admin", path, `{"file":"../app.jar","note":"release"}`); got != http.StatusBadRequest {
		t.Fatalf("invalid name status = %d", got)
	}
	if got := request("admin", path, `{"file":"20261019-120000.jar","note":"`+strings.Repeat("x", 501)+`"}`); got != http.StatusBadRequest {
		t.Fatalf("oversized note status = %d", got)
	}
	if got := request("admin", "/api/nodes/n/services/app/webdir/backups/note", valid); got != http.StatusBadRequest {
		t.Fatalf("web missing scope/path status = %d", got)
	}
}

func TestJarUploadRejectsNoteForOldAgent(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", SafeDeploy: true}, conn: &agentConn{}}
	h := NewHandler(hub, &Config{Token: "token", UIPassword: "admin-password"}, paths, nil)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("note", "保留发布前版本"); err != nil {
		t.Fatal(err)
	}
	file, err := writer.CreateFormFile("file", "app.jar")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("jar bytes")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar?restart=1", &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.SetBasicAuth("admin", "admin-password")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "备份备注") {
		t.Fatalf("old Agent accepted or hid backup note: %d %s", w.Code, w.Body.String())
	}
}
