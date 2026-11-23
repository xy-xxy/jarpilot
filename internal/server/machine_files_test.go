package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestMachineFilesRoleUploadAndDownload(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "token", UIPassword: "admin-password-123"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.saveRole(roleDefinition{ID: "files_ops", Name: "文件操作", Base: "viewer", Menus: []string{"monitoring"}, Actions: []string{"machine.files"}}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("file_user", "files_ops", "file-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("file_user", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("viewer_user", "viewer", "viewer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("viewer_user", true, nil); err != nil {
		t.Fatal(err)
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var uploaded proto.PutFilePayload
	archived, cleanedArchive := false, false
	conn.writeFn = func(m *proto.Message) error {
		var data json.RawMessage
		switch m.Action {
		case proto.ActionMachineFiles:
			data = json.RawMessage(`{"files":[],"path":"/tmp"}`)
		case proto.ActionMachinePutFile:
			if err := json.Unmarshal(m.Payload, &uploaded); err != nil {
				t.Fatal(err)
			}
			data = json.RawMessage(`{"result":"ok"}`)
		case proto.ActionMachineFileChunk:
			data, _ = json.Marshal(proto.FileChunkResult{Data: []byte("ok"), Size: 2, Revision: "r"})
		case proto.ActionMachineArchiveCreate:
			archived = true
			data = json.RawMessage(`{"path":"/tmp/0123456789abcdef0123456789abcdef.zip","size":2}`)
		case proto.ActionMachineArchiveDelete:
			cleanedArchive = true
			data = json.RawMessage(`{"result":"ok"}`)
		default:
			t.Fatalf("unexpected action %s", m.Action)
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", MachineFiles: true, ControlFiles: true, FileDownload: true}, conn: conn}
	handler := newHandler(hub, cfg, paths, nil, accounts)
	request := func(user, pass, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.example"+path, bytes.NewReader(body))
		r.SetBasicAuth(user, pass)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request("file_user", "file-password-123", http.MethodPost, "/api/nodes/n/machine-files", "application/json", []byte(`{"op":"list","path":"/tmp"}`)); w.Code != http.StatusOK {
		t.Fatalf("list denied: %d %s", w.Code, w.Body.String())
	}
	if w := request("viewer_user", "viewer-password-123", http.MethodPost, "/api/nodes/n/machine-files", "application/json", []byte(`{"op":"list","path":"/tmp"}`)); w.Code != http.StatusForbidden {
		t.Fatalf("viewer gained file control: %d", w.Code)
	}
	if w := request("file_user", "file-password-123", http.MethodGet, "/api/nodes/n/machine-files/download?path=%2Ftmp%2Ffile.txt", "", nil); w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Fatalf("download: %d %s", w.Code, w.Body.String())
	}
	if w := request("file_user", "file-password-123", http.MethodGet, "/api/nodes/n/machine-files/download-folder?path=%2Ftmp%2Fdemo", "", nil); w.Code != http.StatusOK || w.Body.String() != "ok" || !archived || !cleanedArchive || !strings.Contains(w.Header().Get("Content-Disposition"), "demo.zip") {
		t.Fatalf("folder download: %d %s, archive=%v cleanup=%v headers=%v", w.Code, w.Body.String(), archived, cleanedArchive, w.Header())
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("path", "/tmp/file.txt")
	_ = writer.WriteField("replace", "1")
	part, err := writer.CreateFormFile("file", "file.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("upload"))
	_ = writer.Close()
	w := request("file_user", "file-password-123", http.MethodPost, "/api/nodes/n/machine-files/upload", writer.FormDataContentType(), body.Bytes())
	if w.Code != http.StatusOK || uploaded.Path != "/tmp/file.txt" || !uploaded.Replace || uploaded.Size != 6 || uploaded.TransferID == "" {
		t.Fatalf("upload: %d %s %+v", w.Code, w.Body.String(), uploaded)
	}
	if strings.Contains(w.Body.String(), "password") {
		t.Fatal("response contained credential")
	}
}
