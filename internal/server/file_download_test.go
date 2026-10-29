package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestFileTreeDownloadsStreamBytesAndEnforceRoles(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []struct{ name, role string }{{"dev", "developer"}, {"ops", "operator"}, {"viewer", "viewer"}} {
		if err := accounts.create(account.name, account.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(account.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	content := bytes.Repeat([]byte{0, 255, 1, 10}, proto.MaxFileDownloadChunk/4+80)
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actions []string
	conn.writeFn = func(m *proto.Message) error {
		var p proto.FileChunkPayload
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			return err
		}
		actions = append(actions, m.Action)
		if p.Limit != proto.MaxFileDownloadChunk || p.Path != "assets/data.bin" || p.Offset < 0 || p.Offset > int64(len(content)) ||
			(p.Offset != 0 && p.Revision != "revision-1") {
			t.Errorf("unexpected chunk request: %+v", p)
		}
		end := p.Offset + int64(p.Limit)
		if end > int64(len(content)) {
			end = int64(len(content))
		}
		data, _ := json.Marshal(proto.FileChunkResult{Data: content[p.Offset:end], Size: int64(len(content)), Revision: "revision-1"})
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", FileDownload: true}, conn: conn}
	h := newHandler(hub, &Config{Token: "token"}, paths, nil, accounts)
	request := func(user, route string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, route, nil)
		r.SetBasicAuth(user, "test-password-123")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	filePath := url.QueryEscape("assets/data.bin")
	for _, tc := range []struct {
		user, route, action, scope string
		status                     int
	}{
		{"dev", "/api/nodes/n/services/app/files/download?scope=web:0&path=" + filePath, proto.ActionReadFileChunk, "web:0", 200},
		{"ops", "/api/nodes/n/services/app/files/download?path=" + filePath, proto.ActionReadFileChunk, "", 200},
		{"dev", "/api/nodes/n/nginx/download?path=" + filePath, proto.ActionNginxReadChunk, "", 200},
		{"viewer", "/api/nodes/n/services/app/files/download?path=" + filePath, "", "", 403},
		{"ops", "/api/nodes/n/nginx/download?path=" + filePath, "", "", 403},
	} {
		before := len(actions)
		w := request(tc.user, tc.route)
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.user, tc.route, w.Code, w.Body.String())
		}
		if tc.status != 200 {
			if len(actions) != before {
				t.Fatal("unauthorized download reached Agent")
			}
			continue
		}
		if !bytes.Equal(w.Body.Bytes(), content) || w.Header().Get("Content-Type") != "application/octet-stream" ||
			!strings.Contains(w.Header().Get("Content-Disposition"), "data.bin") || len(actions) != before+2 || actions[before] != tc.action {
			t.Fatalf("download changed bytes or metadata: %s %d calls", tc.route, len(actions)-before)
		}
	}
	before := len(actions)
	hub.nodes["n"].info.FileDownload = false
	if w := request("dev", "/api/nodes/n/nginx/download?path="+filePath); w.Code != 400 || len(actions) != before {
		t.Fatalf("unsupported Agent still received download: %d", w.Code)
	}
}
