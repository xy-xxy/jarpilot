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
