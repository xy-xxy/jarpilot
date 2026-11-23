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

func webBackupTestServer(t *testing.T, forward bool) (*Hub, http.Handler, *[]proto.Message) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "tok", UIPassword: "admin", ViewerPassword: "viewer"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	if forward {
		conn.localHost = "127.0.0.1"
	}
	var calls []proto.Message
	conn.writeFn = func(msg *proto.Message) error {
		calls = append(calls, *msg)
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		delete(conn.pending, msg.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok","backup_id":"receipt","backups":[]}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{conn: conn, info: proto.NodeInfo{ID: "n", WebBackups: true, ControlFiles: true}}
	return hub, NewHandler(hub, cfg, paths, nil), &calls
}

func TestWebBackupRoutesPermissionsScopeAndCapability(t *testing.T) {
	hub, handler, calls := webBackupTestServer(t, false)
	base := "http://console.example/api/nodes/n/services/app/webdir/"
	for _, tc := range []struct {
		method, suffix, body, password, origin, action string
		status                                         int
	}{
		{"POST", "backup", `{"scope":"web:1"}`, "admin", "", proto.ActionWebBackup, 200},
		{"GET", "backups?scope=web:1", "", "viewer", "", proto.ActionWebBackups, 200},
		{"POST", "backup", `{"scope":"web:0"}`, "viewer", "", "", 403},
		{"POST", "backup", `{"scope":"web:0"}`, "", "", "", 401},
		{"POST", "backup", `{"scope":"web:0"}`, "admin", "https://evil.example", "", 403},
		{"POST", "backup", `{"scope":"web:-1"}`, "admin", "", "", 400},
		{"POST", "backup", `{"scope":"web:0","path":"../secret"}`, "admin", "", "", 400},
		{"POST", "backup", `{"scope":""}`, "admin", "", "", 400},
		{"GET", "backup?scope=web:0", "", "admin", "", "", 405},
		{"POST", "backups", `{"scope":"web:0"}`, "admin", "", "", 405},
		{"GET", "backups?scope=web:foo", "", "admin", "", "", 400},
	} {
		r := httptest.NewRequest(tc.method, base+tc.suffix, strings.NewReader(tc.body))
		if tc.password != "" {
			r.SetBasicAuth("u", tc.password)
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		before := len(*calls)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s %s: HTTP %d %s", tc.method, tc.suffix, w.Code, w.Body.String())
		}
		if tc.action == "" {
			if len(*calls) != before {
				t.Fatal("rejected request reached agent")
			}
		} else {
			if len(*calls) != before+1 || (*calls)[before].Action != tc.action || (*calls)[before].Name != "app" {
				t.Fatalf("wrong RPC: %+v", *calls)
			}
			var p proto.FilePathPayload
			if err := json.Unmarshal((*calls)[before].Payload, &p); err != nil || p.Scope != "web:1" {
				t.Fatalf("scope lost: %+v %v", p, err)
			}
		}
	}
	if views := hub.Nodes(); len(views) != 1 || !views[0].WebBackups {
		t.Fatal("backup capability missing from node view")
	}
	hub.nodes["n"].info.WebBackups = false
	before := len(*calls)
	r := httptest.NewRequest("POST", base+"backup", strings.NewReader(`{"scope":"web:0"}`))
	r.SetBasicAuth("u", "admin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 400 || len(*calls) != before || !strings.Contains(w.Body.String(), "升级") {
		t.Fatalf("legacy agent accepted: %d %s", w.Code, w.Body.String())
	}
}

func TestWebBackupReceiptSurvivesBothUploadTransports(t *testing.T) {
	for _, forward := range []bool{false, true} {
		hub, handler, calls := webBackupTestServer(t, forward)
		for _, tc := range []struct {
			supported bool
			scope     string
			receipt   string
			status    int
		}{{true, "web:0", "verified-receipt", 200}, {false, "web:0", "verified-receipt", 400}, {true, "", "verified-receipt", 400},
			{false, "web:0", "", 400}, {false, "web", "", 400}, {true, "web:0", "", 200}} {
			hub.nodes["n"].info.WebBackups = tc.supported
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			for key, value := range map[string]string{"scope": tc.scope, "path": "index.html", "web_backup_id": tc.receipt} {
				if err := mw.WriteField(key, value); err != nil {
					t.Fatal(err)
				}
			}
			part, err := mw.CreateFormFile("file", "index.html")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte("new frontend")); err != nil {
				t.Fatal(err)
			}
			if err := mw.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/api/nodes/n/services/app/file", &body)
			r.Header.Set("Content-Type", mw.FormDataContentType())
			r.SetBasicAuth("u", "admin")
			before := len(*calls)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("forward=%v status=%d body=%s", forward, w.Code, w.Body.String())
			}
			if tc.status != 200 {
				if len(*calls) != before {
					t.Fatal("unsafe upload reached agent")
				}
				continue
			}
			if len(*calls) != before+1 {
				t.Fatalf("unexpected calls: %+v", *calls)
			}
			var p proto.PutFilePayload
			if err := json.Unmarshal((*calls)[before].Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.WebBackupID != tc.receipt || p.Scope != "web:0" || p.TransferID == "" {
				t.Fatalf("receipt/transport lost: %+v", p)
			}
		}
	}
}

func TestWebFolderSyncRequiresNewAgentAndVerifiedBackup(t *testing.T) {
	hub, handler, calls := webBackupTestServer(t, false)
	request := func(scope, receipt string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for key, value := range map[string]string{"scope": scope, "web_backup_id": receipt, "extract": "1", "sync_directory": "1"} {
			_ = writer.WriteField(key, value)
		}
		file, err := writer.CreateFormFile("file", "frontend.zip")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write([]byte("zip content"))
		_ = writer.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/file", &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		r.SetBasicAuth("u", "admin")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request("web:0", "receipt"); w.Code != http.StatusConflict || len(*calls) != 0 {
		t.Fatalf("old Agent silently overlaid folder: %d %s", w.Code, w.Body.String())
	}
	hub.nodes["n"].info.WebDirectorySync = true
	if w := request("web:0", ""); w.Code != http.StatusBadRequest || len(*calls) != 0 {
		t.Fatalf("folder sync without backup accepted: %d %s", w.Code, w.Body.String())
	}
	if w := request("", "receipt"); w.Code != http.StatusBadRequest || len(*calls) != 0 {
		t.Fatalf("non-web folder sync accepted: %d %s", w.Code, w.Body.String())
	}
	if w := request("web:0", "receipt"); w.Code != http.StatusOK || len(*calls) != 1 {
		t.Fatalf("new Agent folder sync failed: %d %s", w.Code, w.Body.String())
	}
	var payload proto.PutFilePayload
	if err := json.Unmarshal((*calls)[0].Payload, &payload); err != nil || !payload.SyncDirectory || !payload.Extract || payload.WebBackupID != "receipt" {
		t.Fatalf("sync payload lost: %+v %v", payload, err)
	}
}
