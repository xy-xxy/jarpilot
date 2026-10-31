package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestDatabaseDataRoutesPermissionsAndParameters(t *testing.T) {
	hub, handler, calls := webBackupTestServer(t, false)
	hub.nodes["n"].info.DBData = true
	for _, tc := range []struct {
		method, suffix, body, password, origin string
		status                                 int
	}{
		{"GET", "?op=tables&expected=revision", "", "viewer", "", 200},
		{"GET", "?op=schema&table=Order%20Items", "", "viewer", "", 200},
		{"GET", "?op=rows&table=orders&offset=50&limit=50&filter_column=name&filter_op=contains&filter_value=%27%20OR%201%3D1&sort_column=id&sort_desc=true&expected=revision", "", "viewer", "", 200},
		{"GET", "?op=scan&cursor=0&pattern=user%3A*&limit=100", "", "viewer", "", 200},
		{"GET", "?op=get&key=", "", "viewer", "", 200},
		{"POST", "", `{"op":"insert","table":"orders","values":{"note":"","age":null},"expected":"revision"}`, "admin", "", 200},
		{"POST", "", `{"op":"update","table":"orders","values":{"name":"O'Reilly"},"row_token":"snapshot","expected":"revision","name":"wrong-connection"}`, "admin", "", 200},
		{"POST", "", `{"op":"set","key":"","key_type":"string","value":"","expected":"revision"}`, "admin", "", 200},
		{"POST", "", `{"op":"delete","key":"test","row_token":"snapshot","expected":"revision"}`, "admin", "", 200},
		{"POST", "", `{"op":"expire","key":"test","ttl":-1,"row_token":"snapshot","expected":"revision"}`, "admin", "", 200},
		{"POST", "", `{"op":"delete","key":"test","row_token":"snapshot","expected":"revision"}`, "viewer", "", 403},
		{"POST", "", `{"op":"delete","key":"test","row_token":"snapshot","expected":"revision"}`, "admin", "https://evil.example", 403},
		{"GET", "?op=tables", "", "", "", 401},
		{"DELETE", "", "", "admin", "", 405},
		{"GET", "?op=delete&key=test", "", "admin", "", 400},
		{"GET", "?op=tables&query=DROP+TABLE+users", "", "viewer", "", 400},
		{"GET", "?op=rows&table=x&limit=201", "", "viewer", "", 400},
		{"GET", "?op=rows&table=x&offset=-1", "", "viewer", "", 400},
		{"GET", "?op=rows&table=x&offset=100001", "", "viewer", "", 400},
		{"GET", "?op=rows&table=x&sort_desc=invalid", "", "viewer", "", 400},
		{"GET", "?op=rows&table=x&filter_op=eq%7Ccontains", "", "viewer", "", 400},
		{"GET", "?op=tables&op=delete", "", "viewer", "", 400},
		{"GET", "?op=schema", "", "viewer", "", 400},
		{"GET", "?op=get", "", "viewer", "", 400},
		{"POST", "", `{"op":"insert","table":"orders","values":{"age":123},"expected":"revision"}`, "admin", "", 400},
		{"POST", "", `{"op":"insert","table":"orders","values":{},"expected":"revision","sql":"DROP TABLE users"}`, "admin", "", 400},
		{"POST", "", `{"op":"set","key_type":"string","value":"x","expected":"revision"}`, "admin", "", 400},
		{"POST", "", `{"op":"set","key":"x","key_type":"string","expected":"revision"}`, "admin", "", 400},
		{"POST", "", `{"op":"set","key":"x","key_type":"string","value":null,"expected":"revision"}`, "admin", "", 400},
		{"POST", "", `{"op":"delete","key":"x","expected":"revision"}`, "admin", "", 400},
		{"POST", "", `{"op":"delete","table":"orders","row_token":"snapshot"}`, "admin", "", 400},
		{"POST", "", `{"op":"expire","key":"x","row_token":"snapshot","expected":"revision"}`, "admin", "", 400},
		{"POST", "", `{"op":"expire","key":"x","row_token":"snapshot","expected":"revision","ttl":0}`, "admin", "", 400},
		{"POST", "", `{"op":"tables","expected":"revision"}`, "admin", "", 400},
		{"POST", "", `{"op":"insert","table":"x","expected":"revision"} {}`, "admin", "", 400},
	} {
		before := len(*calls)
		r := httptest.NewRequest(tc.method, "http://console.example/api/nodes/n/db/main/data"+tc.suffix, strings.NewReader(tc.body))
		if tc.password != "" {
			r.SetBasicAuth("u", tc.password)
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s %s %s: got %d %s", tc.method, tc.suffix, tc.body, w.Code, w.Body.String())
		}
		if tc.status != 200 {
			if len(*calls) != before {
				t.Fatalf("rejected request reached Agent: %s", tc.body)
			}
			continue
		}
		if len(*calls) != before+1 || (*calls)[before].Action != proto.ActionDBData {
			t.Fatal("missing structured database RPC")
		}
		var p proto.DBDataPayload
		if err := json.Unmarshal((*calls)[before].Payload, &p); err != nil || p.Name != "main" {
			t.Fatalf("connection route not preserved: %+v %v", p, err)
		}
		if p.Op == "rows" && (p.FilterValue != "' OR 1=1" || p.Offset != 50 || p.Limit != 50 || !p.SortDesc) {
			t.Fatalf("query parameters lost: %+v", p)
		}
		if p.Op == "insert" && (p.Values["age"] != nil || p.Values["note"] == nil || *p.Values["note"] != "") {
			t.Fatal("NULL and empty string conflated")
		}
		if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"elapsed_ms"`) {
			t.Fatal("missing no-store or elapsed time")
		}
	}
	if !hub.Nodes()[0].DBData {
		t.Fatal("database capability missing from node view")
	}
	hub.nodes["n"].info.DBData = false
	before := len(*calls)
	r := httptest.NewRequest("GET", "http://console.example/api/nodes/n/db/main/data?op=tables", nil)
	r.SetBasicAuth("u", "admin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 400 || len(*calls) != before || !strings.Contains(w.Body.String(), "升级") {
		t.Fatal("legacy Agent did not get explicit upgrade guidance")
	}
}

func TestDatabaseCommandAndConfigIdentity(t *testing.T) {
	_, handler, calls := webBackupTestServer(t, false)
	for _, tc := range []struct {
		method, path, body, pass string
		status                   int
		action                   string
	}{
		{"POST", "/api/nodes/n/db/main/query", `{"query":"SELECT 1","expected":"revision"}`, "admin", 200, proto.ActionDBQuery},
		{"POST", "/api/nodes/n/db/main/query", `{"query":"UPDATE items SET value=1; SELECT value FROM items","expected":"revision","batch":true}`, "admin", 200, proto.ActionDBBatch},
		{"POST", "/api/nodes/n/db/main/ping", `{"expected":"revision"}`, "admin", 200, proto.ActionDBPing},
		{"POST", "/api/nodes/n/db/main/ping", "", "admin", 200, proto.ActionDBPing},
		{"DELETE", "/api/nodes/n/db/main?expected=revision", "", "admin", 200, proto.ActionDBRemove},
		{"POST", "/api/nodes/n/db", `{"name":"main","type":"mysql","host":"localhost","port":3306,"revision":"revision","create_only":true}`, "admin", 200, proto.ActionDBSet},
		{"POST", "/api/nodes/n/db/main/query", `{"query":"SELECT 1"}`, "viewer", 403, ""},
		{"POST", "/api/nodes/n/db/main/query", `{"query":"SELECT 1"} {}`, "admin", 400, ""},
		{"POST", "/api/nodes/n/db/main/query", `{bad`, "admin", 400, ""},
		{"POST", "/api/nodes/n/db/main/query", `{"query":" "}`, "admin", 400, ""},
		{"POST", "/api/nodes/n/db/main/query", `{"query":"SELECT 1","unexpected":true}`, "admin", 400, ""},
		{"POST", "/api/nodes/n/db", `{"name":"main","bad_field":true}`, "admin", 400, ""},
	} {
		before := len(*calls)
		r := httptest.NewRequest(tc.method, "http://console.example"+tc.path, strings.NewReader(tc.body))
		r.SetBasicAuth("u", tc.pass)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if tc.action == "" {
			if len(*calls) != before {
				t.Fatal("invalid request reached Agent")
			}
			continue
		}
		if len(*calls) != before+1 || (*calls)[before].Action != tc.action {
			t.Fatal("wrong action")
		}
		if strings.Contains(tc.body, "revision") || strings.Contains(tc.path, "expected=") {
			if !strings.Contains(string((*calls)[before].Payload), `"revision"`) {
				t.Fatal("connection revision was not forwarded")
			}
		}
	}
}
