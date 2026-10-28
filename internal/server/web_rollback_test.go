package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestWebRollbackRoutePermissionsAndPayload(t *testing.T) {
	hub, handler, calls := webBackupTestServer(t, false)
	hub.nodes["n"].info.WebRollback = true
	const file = "20261015-120000.123456789-0123456789abcdef.zip"
	payload := proto.WebRollbackPayload{Scope: "web:1", File: file, ExpectedPath: "/agent/backups/app/web/hash/" + file}
	for _, tc := range []struct {
		method, password, origin, body string
		capable                        bool
		want                           int
	}{
		{http.MethodPost, "admin", "", `{"scope":"web:1","file":"` + file + `","expected_path":"` + payload.ExpectedPath + `"}`, true, 200},
		{http.MethodPost, "viewer", "", `{}`, true, 403},
		{http.MethodPost, "", "", `{}`, true, 401},
		{http.MethodPost, "admin", "https://evil.example", `{}`, true, 403},
		{http.MethodGet, "admin", "", "", true, 405},
		{http.MethodPost, "admin", "", `{"scope":"web:1","file":"../bad.zip","expected_path":"/tmp/bad"}`, true, 400},
		{http.MethodPost, "admin", "", `{"scope":"web:1","file":"` + file + `"}`, true, 400},
		{http.MethodPost, "admin", "", `{"scope":"web:1","file":"` + file + `","expected_path":"/tmp/x"}`, false, 400},
	} {
		hub.nodes["n"].info.WebRollback = tc.capable
		r := httptest.NewRequest(tc.method, "/api/nodes/n/services/app/webdir/rollback", strings.NewReader(tc.body))
		if tc.password != "" {
			r.SetBasicAuth("u", tc.password)
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		before := len(*calls)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s %s cap=%v: %d %s", tc.method, tc.password, tc.capable, w.Code, w.Body.String())
		}
		if tc.want != 200 {
			if len(*calls) != before {
				t.Fatal("rejected rollback reached Agent")
			}
			continue
		}
		if len(*calls) != before+1 || (*calls)[before].Action != proto.ActionWebRollback || (*calls)[before].Name != "app" {
			t.Fatalf("wrong rollback action: %+v", *calls)
		}
		var actual proto.WebRollbackPayload
		if err := json.Unmarshal((*calls)[before].Payload, &actual); err != nil || actual != payload {
			t.Fatalf("rollback payload changed: %+v %v", actual, err)
		}
	}
}
