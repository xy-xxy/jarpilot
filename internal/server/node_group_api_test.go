package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestNodeGroupAPIAndPermissions(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("tok", paths.NodesFile())
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", Name: "test node"}}
	hub.mu.Lock()
	hub.saveStateLocked()
	hub.mu.Unlock()
	h := NewHandler(hub, &Config{UIPassword: "admin", ViewerPassword: "viewer"}, paths, nil)
	call := func(method, endpoint, body, pass, origin string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://console.example"+endpoint, strings.NewReader(body))
		if pass != "" {
			r.SetBasicAuth("u", pass)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, pass := range []string{"admin", "viewer"} {
		w := call("GET", "/api/node-groups", "", pass, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"groups":[]`) {
			t.Fatalf("empty group listing: %d %s", w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		pass, origin string
		code         int
	}{{"viewer", "", 403}, {"", "", 401}, {"admin", "https://evil.example", 403}} {
		w := call("POST", "/api/node-groups", `{"name":"生产环境"}`, tc.pass, tc.origin)
		if w.Code != tc.code {
			t.Fatalf("create permission: %d %s", w.Code, w.Body.String())
		}
	}
	w := call("POST", "/api/node-groups", `{"name":"生产环境"}`, "admin", "")
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Group NodeGroup `json:"group"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Group.ID == "" || created.Group.Name != "生产环境" {
		t.Fatalf("created: %+v %v", created, err)
	}
	id := created.Group.ID
	for _, endpoint := range []string{"/api/node-groups/" + id + "/rename", "/api/node-groups/" + id + "/delete", "/api/nodes/n/group"} {
		for _, tc := range []struct {
			pass, origin string
			code         int
		}{{"viewer", "", 403}, {"", "", 401}, {"admin", "https://evil.example", 403}} {
			if w := call("POST", endpoint, `{"name":"变更","group_id":""}`, tc.pass, tc.origin); w.Code != tc.code {
				t.Fatalf("%s permission: %d", endpoint, w.Code)
			}
		}
		if w := call("GET", endpoint, "", "admin", ""); w.Code != 405 {
			t.Fatalf("unsafe GET accepted: %s %d", endpoint, w.Code)
		}
	}
	for _, body := range []string{`{}`, `{"group_id":null}`, `{"group_id":12}`, `{"group_id":"unknown"}`} {
		if w := call("POST", "/api/nodes/n/group", body, "admin", ""); w.Code != 400 {
			t.Fatalf("invalid assignment accepted: %s %d", body, w.Code)
		}
	}
	body, _ := json.Marshal(map[string]string{"group_id": id})
	if w := call("POST", "/api/nodes/n/group", string(body), "admin", ""); w.Code != 200 {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	if got := hub.Nodes()[0].GroupID; got != id {
		t.Fatalf("node view group: %q", got)
	}
	if w := call("POST", "/api/node-groups/"+id+"/rename", `{"name":"华东生产"}`, "admin", ""); w.Code != 200 {
		t.Fatalf("rename: %d %s", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/node-groups", `{"name":"华东生产"}`, "admin", ""); w.Code != 400 {
		t.Fatal("duplicate name accepted")
	}
	if w := call("POST", "/api/node-groups", `{"name":"根目录"}`, "admin", ""); w.Code != 400 {
		t.Fatal("reserved root name accepted")
	}
	restored := NewHub("tok", paths.NodesFile())
	groups, err := restored.NodeGroups()
	if err != nil || len(groups) != 1 || groups[0].Name != "华东生产" || restored.Nodes()[0].GroupID != id {
		t.Fatalf("metadata not persisted: %+v %v", groups, err)
	}
	if w := call("POST", "/api/node-groups/"+id+"/delete", `{}`, "admin", ""); w.Code != 200 {
		t.Fatalf("delete group: %d %s", w.Code, w.Body.String())
	}
	if len(hub.Nodes()) != 1 || hub.Nodes()[0].GroupID != "" {
		t.Fatal("deleting group removed node or did not move it to root")
	}
	if restored := NewHub("tok", paths.NodesFile()); len(restored.Nodes()) != 1 || restored.Nodes()[0].GroupID != "" {
		t.Fatal("root assignment not persisted")
	}
	entries := NewAuditor(paths.AuditLog()).ReadLast(100)
	found := false
	for _, entry := range entries {
		if entry.Path == "/api/node-groups/"+id+"/delete" && entry.Status == http.StatusOK {
			found = true
		}
	}
	if !found {
		t.Fatal("group deletion was not audited")
	}
}

func TestWebFileTreeQueryForwarding(t *testing.T) {
	_, h, calls := webBackupTestServer(t, false)
	for _, endpoint := range []string{"/api/nodes/n/services/app/files?scope=web:1&path=assets%2Fdeep&tree=1&offset=1000", "/api/nodes/n/services/app/files?scope=web:0"} {
		r := httptest.NewRequest("GET", endpoint, nil)
		r.SetBasicAuth("u", "viewer")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("file tree read: %d %s", w.Code, w.Body.String())
		}
	}
	if len(*calls) != 2 {
		t.Fatalf("calls=%d", len(*calls))
	}
	var first, legacy proto.FilePathPayload
	if err := json.Unmarshal((*calls)[0].Payload, &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal((*calls)[1].Payload, &legacy); err != nil {
		t.Fatal(err)
	}
	if !first.Tree || first.Path != "assets/deep" || first.Scope != "web:1" || first.Offset != 1000 || (*calls)[0].Action != proto.ActionListFiles {
		t.Fatalf("tree params lost: %+v", first)
	}
	if legacy.Tree || legacy.Path != "" || legacy.Offset != 0 || legacy.Scope != "web:0" {
		t.Fatalf("legacy params changed: %+v", legacy)
	}
	for _, offset := range []string{"-1", "abc", "1000001", "999999999999999999999"} {
		r := httptest.NewRequest("GET", "/api/nodes/n/services/app/files?tree=1&scope=web:0&offset="+offset, nil)
		r.SetBasicAuth("u", "viewer")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 || len(*calls) != 2 {
			t.Fatalf("invalid offset dispatched: %s %d", offset, w.Code)
		}
	}
}
