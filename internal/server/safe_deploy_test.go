package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"jarpilot/internal/proto"
)

func TestBatchJarDeploymentStopsAfterCanaryFailure(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("tok", paths.NodesFile())
	calls := map[string]int{}
	for _, id := range []string{"first", "second"} {
		id := id
		conn := &agentConn{pending: make(map[string]chan *proto.Message)}
		conn.writeFn = func(m *proto.Message) error {
			calls[id]++
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			ch <- &proto.Message{OK: false, Error: "新 JAR 验收失败；已自动回滚"}
			return nil
		}
		hub.nodes[id] = &nodeEntry{info: proto.NodeInfo{ID: id, Name: id, SafeDeploy: true}, conn: conn}
	}
	group, err := hub.CreateNodeGroup("县区")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		if err := hub.SetNodeGroup(id, group.ID); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(hub, &Config{UIPassword: "admin-secret"}, paths, nil)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("targets", "second"); err != nil {
		t.Fatal(err)
	}
	file, err := mw.CreateFormFile("file", "app.jar")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("new jar")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/first/services/app/jar?restart=1", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.SetBasicAuth("admin", "admin-secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var result struct {
		Results []struct {
			OK      bool `json:"ok"`
			Skipped bool `json:"skipped"`
		} `json:"results"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Results) != 2 || result.Results[0].OK || !result.Results[1].Skipped {
		t.Fatalf("batch failure result=%d %s", w.Code, w.Body.String())
	}
	if calls["first"] != 1 || calls["second"] != 0 {
		t.Fatalf("later node received deployment after failure: %+v", calls)
	}
}

// Deploying one JAR to several machines works only between machines of one
// group; ungrouped machines are deployed one at a time.
func TestJarDeployToOtherMachinesStaysInOneGroup(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("tok", paths.NodesFile())
	var mu sync.Mutex
	deployed := map[string]int{}
	for _, id := range []string{"beian", "sunwu", "xunke", "root1", "root2"} {
		id := id
		conn := &agentConn{pending: make(map[string]chan *proto.Message)}
		conn.writeFn = func(m *proto.Message) error {
			if m.Action == proto.ActionUpdateJar {
				mu.Lock()
				deployed[id]++
				mu.Unlock()
			}
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{OK: true, Data: json.RawMessage(`{}`)}
			}
			return nil
		}
		hub.nodes[id] = &nodeEntry{info: proto.NodeInfo{ID: id, Name: id, SafeDeploy: true}, conn: conn}
	}
	heihe, err := hub.CreateNodeGroup("黑河")
	if err != nil {
		t.Fatal(err)
	}
	other, err := hub.CreateNodeGroup("绥化")
	if err != nil {
		t.Fatal(err)
	}
	for id, group := range map[string]string{"beian": heihe.ID, "sunwu": heihe.ID, "xunke": other.ID} {
		if err := hub.SetNodeGroup(id, group); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(hub, &Config{UIPassword: "admin-secret"}, paths, nil)
	deploy := func(node, targets string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		if targets != "" {
			if err := mw.WriteField("targets", targets); err != nil {
				t.Fatal(err)
			}
		}
		file, err := mw.CreateFormFile("file", "app.jar")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("new jar")); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/"+node+"/services/app/jar?restart=1", &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.SetBasicAuth("admin", "admin-secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	took := func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		out := deployed
		deployed = map[string]int{}
		return out
	}

	if w := deploy("beian", "sunwu"); w.Code != http.StatusOK {
		t.Fatalf("same group: %d %s", w.Code, w.Body.String())
	}
	if got := took(); len(got) != 2 || got["beian"] != 1 || got["sunwu"] != 1 {
		t.Fatalf("same group deployed %+v", got)
	}

	for _, c := range []struct{ node, targets, want string }{
		{"beian", "sunwu,xunke", "xunke 在分组“绥化”，beian 在分组“黑河”；只能同时部署到同一分组的机器"},
		{"beian", "root1", "root1 未分组，beian 在分组“黑河”；只能同时部署到同一分组的机器"},
		{"root1", "root2", "root1 未分组，不能同时部署到其它机器；要一起部署，先把这些机器移到同一个分组"},
		{"root1", "beian", "root1 未分组，不能同时部署到其它机器"},
	} {
		w := deploy(c.node, c.targets)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Fatalf("%s + %s: %d %s", c.node, c.targets, w.Code, w.Body.String())
		}
		if got := took(); len(got) != 0 {
			t.Fatalf("%s + %s reached machines %+v", c.node, c.targets, got)
		}
	}

	// One machine on its own is still deployed, grouped or not.
	for _, node := range []string{"root1", "xunke"} {
		if w := deploy(node, ""); w.Code != http.StatusOK {
			t.Fatalf("single %s: %d %s", node, w.Code, w.Body.String())
		}
		if got := took(); len(got) != 1 || got[node] != 1 {
			t.Fatalf("single %s deployed %+v", node, got)
		}
	}

	// While the group file cannot be read every machine looks ungrouped, so
	// nothing is deployed together.
	hub.mu.Lock()
	hub.groupLoadErr = errors.New("broken")
	hub.mu.Unlock()
	if w := deploy("beian", "sunwu"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "无法确认机器所在分组") {
		t.Fatalf("unreadable groups: %d %s", w.Code, w.Body.String())
	}
	if got := took(); len(got) != 0 {
		t.Fatalf("unreadable groups reached machines %+v", got)
	}
}
