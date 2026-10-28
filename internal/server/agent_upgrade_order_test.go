package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestAgentUpgradeOrdersChildrenBeforeJump(t *testing.T) {
	hub := NewHub("token", t.TempDir()+"/nodes.json")
	hub.nodes["jump"] = &nodeEntry{info: proto.NodeInfo{ID: "jump"}, conn: &agentConn{}}
	hub.nodes["child"] = &nodeEntry{info: proto.NodeInfo{ID: "child"}, conn: &agentConn{dialEndpoint: "tls://via://jump/10.0.0.2:7720"}}
	hub.nodes["grandchild"] = &nodeEntry{info: proto.NodeInfo{ID: "grandchild"}, conn: &agentConn{dialEndpoint: "legacy://tls://via://child/10.0.0.3:7720"}}
	hub.nodes["other"] = &nodeEntry{info: proto.NodeInfo{ID: "other"}, conn: &agentConn{}}
	a := &apiServer{hub: hub}
	ordered, via, err := a.orderAgentUpgradeTargets([]string{"jump", "other", "child", "grandchild", "jump"})
	if err != nil || !reflect.DeepEqual(ordered, []string{"grandchild", "child", "jump", "other"}) || via["child"] != "jump" || via["grandchild"] != "child" {
		t.Fatalf("order=%v via=%v err=%v", ordered, via, err)
	}
	hub.nodes["jump"].conn.dialEndpoint = "via://grandchild/10.0.0.1:7720"
	if _, _, err := a.orderAgentUpgradeTargets([]string{"jump", "child", "grandchild"}); err == nil || !strings.Contains(err.Error(), "循环") {
		t.Fatalf("cycle accepted: %v", err)
	}
}

func TestAgentUpgradeWaitsForReplacementConnection(t *testing.T) {
	hub := NewHub("token", t.TempDir()+"/nodes.json")
	old := &agentConn{}
	hub.nodes["child"] = &nodeEntry{info: proto.NodeInfo{ID: "child", Version: "old"}, conn: old}
	a := &apiServer{hub: hub}
	done := make(chan error, 1)
	go func() { done <- a.waitAgentUpgradeReconnect("child", old, "new", func() bool { return false }) }()
	time.Sleep(20 * time.Millisecond)
	hub.mu.Lock()
	hub.nodes["child"].conn = &agentConn{}
	hub.nodes["child"].info.Version = "new"
	hub.mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reconnected Agent was not recognized")
	}
}

func TestBatchUpgradeSkipsJumpWhenChildCannotUpgrade(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	hub.nodes["jump"] = &nodeEntry{info: proto.NodeInfo{ID: "jump", PreserveUpgrade: true}, conn: &agentConn{}}
	hub.nodes["child"] = &nodeEntry{info: proto.NodeInfo{ID: "child"}, conn: &agentConn{dialEndpoint: "via://jump/10.0.0.2:7720"}}
	h := NewHandler(hub, &Config{Token: "token", UIPassword: "admin-password"}, paths, nil)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("targets", "jump,child"); err != nil {
		t.Fatal(err)
	}
	file, err := mw.CreateFormFile("file", "agent.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("fake binary")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/agents/upgrade", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.SetBasicAuth("admin", "admin-password")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var result struct {
		Results []struct {
			Node    string `json:"node"`
			OK      bool   `json:"ok"`
			Skipped bool   `json:"skipped"`
		} `json:"results"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Results) != 2 || result.Results[0].Node != "child" || result.Results[0].OK || result.Results[1].Node != "jump" || !result.Results[1].Skipped {
		t.Fatalf("batch result: %d %s", w.Code, w.Body.String())
	}
}
