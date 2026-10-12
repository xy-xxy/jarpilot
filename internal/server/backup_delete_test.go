package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestDeleteBackupRequiresAdminCapabilityAndValidTarget(t *testing.T) {
	jar := "20261010-120000.jar"
	zip := "20261010-120000.123456789-0123456789abcdef.zip"
	for _, web := range []bool{false, true} {
		hub, handler, calls := webBackupTestServer(t, false)
		hub.nodes["n"].info.BackupDelete = true
		endpoint, file, scope := "/api/nodes/n/services/app/backups/delete", jar, ""
		if web {
			endpoint, file, scope = "/api/nodes/n/services/app/webdir/backups/delete", zip, "web:1"
		}
		for _, tc := range []struct {
			method, pass, origin string
			supported            bool
			want                 int
		}{
			{"POST", "admin", "", true, 200},
			{"POST", "viewer", "", true, 403},
			{"POST", "", "", true, 401},
			{"POST", "admin", "https://evil.example", true, 403},
			{"GET", "admin", "", true, 405},
			{"DELETE", "admin", "", true, 405},
			{"POST", "admin", "", false, 400},
		} {
			hub.nodes["n"].info.BackupDelete = tc.supported
			payload := proto.DeleteBackupPayload{File: file, Scope: scope, ExpectedPath: "/agent/backups/app/" + file}
			body, _ := json.Marshal(payload)
			r := httptest.NewRequest(tc.method, "http://console.example"+endpoint, strings.NewReader(string(body)))
			if tc.pass != "" {
				r.SetBasicAuth("u", tc.pass)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			before := len(*calls)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("web=%v %s/%s/cap=%v: %d %s", web, tc.method, tc.pass, tc.supported, w.Code, w.Body.String())
			}
			if tc.want != 200 {
				if len(*calls) != before {
					t.Fatal("rejected deletion reached Agent")
				}
				continue
			}
			if len(*calls) != before+1 || (*calls)[before].Action != proto.ActionDeleteBackup || (*calls)[before].Name != "app" {
				t.Fatalf("unexpected action: %+v", *calls)
			}
			var actual proto.DeleteBackupPayload
			if err := json.Unmarshal((*calls)[before].Payload, &actual); err != nil || actual != payload {
				t.Fatalf("delete target changed: %+v %v", actual, err)
			}
		}
		hub.nodes["n"].info.BackupDelete = true
		if view := hub.Nodes(); len(view) != 1 || !view[0].BackupDelete {
			t.Fatal("delete capability missing")
		}
		for _, invalid := range []string{"", "../" + file, "/tmp/" + file, `C:\backups\` + file, "backup.txt", ".", "web/" + file} {
			body, _ := json.Marshal(proto.DeleteBackupPayload{File: invalid, Scope: scope})
			r := httptest.NewRequest("POST", endpoint, strings.NewReader(string(body)))
			r.SetBasicAuth("u", "admin")
			before := len(*calls)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != 400 || len(*calls) != before {
				t.Fatalf("invalid file accepted: %q HTTP%d", invalid, w.Code)
			}
		}
		for _, invalidScope := range []string{"web:-1", "web:bad", "unknown"} {
			body, _ := json.Marshal(proto.DeleteBackupPayload{File: file, Scope: invalidScope})
			r := httptest.NewRequest("POST", endpoint, strings.NewReader(string(body)))
			r.SetBasicAuth("u", "admin")
			before := len(*calls)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != 400 || len(*calls) != before {
				t.Fatalf("invalid scope accepted: %q HTTP%d", invalidScope, w.Code)
			}
		}
		wrongScope := "web:0"
		if web {
			wrongScope = ""
		}
		body, _ := json.Marshal(proto.DeleteBackupPayload{File: file, Scope: wrongScope})
		r := httptest.NewRequest("POST", endpoint, strings.NewReader(string(body)))
		r.SetBasicAuth("u", "admin")
		before := len(*calls)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 400 || len(*calls) != before {
			t.Fatal("backup kind and scope mismatch reached Agent")
		}
	}
}
