package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestNginxFileTreeQueryAndPermissions(t *testing.T) {
	_, handler, calls := webBackupTestServer(t, false)
	for _, tc := range []struct {
		query, password string
		status          int
		expected        proto.FilePathPayload
	}{
		{"?tree=1&path=sites%2Fproduction&offset=1000", "viewer", 200, proto.FilePathPayload{Tree: true, Path: "sites/production", Offset: 1000}},
		{"?tree=1&path=&offset=0", "admin", 200, proto.FilePathPayload{Tree: true}},
		{"", "viewer", 200, proto.FilePathPayload{}},
		{"?tree=1", "", 401, proto.FilePathPayload{}},
		{"?tree=1&offset=-1", "viewer", 400, proto.FilePathPayload{}},
		{"?tree=1&offset=abc", "viewer", 400, proto.FilePathPayload{}},
		{"?tree=1&offset=1000001", "viewer", 400, proto.FilePathPayload{}},
		{"?tree=1&offset=999999999999999999999", "viewer", 400, proto.FilePathPayload{}},
	} {
		before := len(*calls)
		r := httptest.NewRequest("GET", "/api/nodes/n/nginx/files"+tc.query, nil)
		if tc.password != "" {
			r.SetBasicAuth("u", tc.password)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.query, tc.password, w.Code, w.Body.String())
		}
		if tc.status != 200 {
			if len(*calls) != before {
				t.Fatal("rejected tree request reached agent")
			}
			continue
		}
		if len(*calls) != before+1 || (*calls)[before].Action != proto.ActionNginxFiles || (*calls)[before].Name != "" {
			t.Fatalf("unexpected RPC: %+v", *calls)
		}
		var actual proto.FilePathPayload
		if err := json.Unmarshal((*calls)[before].Payload, &actual); err != nil || actual != tc.expected {
			t.Fatalf("tree query changed: %+v %v", actual, err)
		}
	}
	// Read-only tree browsing must not grant write/delete/test/reload permissions.
	for _, path := range []string{"write", "delete", "exec"} {
		before := len(*calls)
		r := httptest.NewRequest("POST", "/api/nodes/n/nginx/"+path, strings.NewReader(`{"path":"sites/a.conf","op":"reload","content":"changed"}`))
		r.SetBasicAuth("u", "viewer")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 403 || len(*calls) != before {
			t.Fatalf("viewer could mutate proxy via %s", path)
		}
	}
}

func TestNginxDirectoryMutationRoutes(t *testing.T) {
	_, handler, calls := webBackupTestServer(t, false)
	for _, tc := range []struct {
		endpoint, body, role, action string
		status                       int
	}{
		{"rename-file", `{"path":"sites/old.conf","new_name":"new.conf"}`, "admin", proto.ActionNginxRenameFile, 200},
		{"rename-dir", `{"path":"sites/old","new_name":"new"}`, "admin", proto.ActionNginxRenameDir, 200},
		{"delete-dir", `{"path":"sites/new"}`, "admin", proto.ActionNginxDeleteDir, 200},
		{"rename-file", `{"path":"sites/old.conf","new_name":"new.conf"}`, "viewer", "", 403},
		{"rename-dir", `{"path":"sites/old","new_name":"new"}`, "viewer", "", 403},
		{"delete-dir", `{"path":"sites/new"}`, "viewer", "", 403},
		{"rename-dir", `{"path":`, "admin", "", 400},
		{"rename-file", `{"path":`, "admin", "", 400},
	} {
		before := len(*calls)
		r := httptest.NewRequest("POST", "/api/nodes/n/nginx/"+tc.endpoint, strings.NewReader(tc.body))
		r.SetBasicAuth("u", tc.role)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.endpoint, tc.role, w.Code, w.Body.String())
		}
		if tc.action == "" {
			if len(*calls) != before {
				t.Fatal("rejected directory mutation reached Agent")
			}
			continue
		}
		if len(*calls) != before+1 || (*calls)[before].Action != tc.action {
			t.Fatalf("directory mutation was not forwarded: %+v", *calls)
		}
	}
}
