package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestAgentUpgradeGateRejectsSameNodeMutations(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "token", UIPassword: "admin-password-123"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(m *proto.Message) error {
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", PreserveUpgrade: true}, conn: conn}
	active, err := hub.beginNodeMutation("n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.reserveNodeUpgrade("n"); err == nil {
		t.Fatal("Agent upgrade started during active mutation")
	}
	active()
	release, err := hub.reserveNodeUpgrade("n")
	if err != nil {
		t.Fatal(err)
	}
	if !hub.Nodes()[0].AgentUpgrading {
		t.Fatal("upgrade status missing from node view")
	}
	if _, err := hub.CallT("n", proto.ActionStart, "app", nil, time.Second); err == nil {
		t.Fatal("service start ran during upgrade")
	}
	if _, err := hub.CallT("n", proto.ActionGet, "app", nil, time.Second); err != nil {
		t.Fatalf("read-only inspection blocked: %v", err)
	}
	a := &apiServer{hub: hub, paths: paths}
	if _, err := a.callFile("n", proto.ActionPutFile, "app", proto.PutFilePayload{}, time.Second); err == nil {
		t.Fatal("file update ran during upgrade")
	}
	handler := NewHandler(hub, cfg, paths, nil)
	r := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/services/app/jar", strings.NewReader("upload body"))
	r.SetBasicAuth("admin", cfg.UIPassword)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("upload body was accepted during upgrade: %d %s", w.Code, w.Body.String())
	}
	release()
	if hub.Nodes()[0].AgentUpgrading {
		t.Fatal("upgrade status stuck after release")
	}
	if _, err := hub.CallT("n", proto.ActionStart, "app", nil, time.Second); err != nil {
		t.Fatalf("mutation remained blocked: %v", err)
	}
}

func TestFailedAgentUpgradeUploadReleasesNode(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", PreserveUpgrade: true}, conn: &agentConn{}}
	a := &apiServer{hub: hub, paths: paths}
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/agent", strings.NewReader("invalid multipart"))
	w := httptest.NewRecorder()
	a.handleAgentUpdate(w, r, "n")
	if w.Code == http.StatusOK || hub.nodeUpgrading("n") {
		t.Fatalf("failed upload left node locked: %d", w.Code)
	}
}

func TestJumpAgentUpgradeIgnoresActiveRelayReads(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	requestID := make(chan string, 1)
	conn.writeFn = func(message *proto.Message) error {
		requestID <- message.ID
		return nil
	}
	hub.nodes["jump"] = &nodeEntry{info: proto.NodeInfo{ID: "jump", PreserveUpgrade: true}, conn: conn}
	finished := make(chan error, 1)
	go func() {
		_, err := hub.CallT("jump", proto.ActionRelayRead, "", proto.RelayPayload{ID: "downstream", WaitMS: 20000}, time.Second)
		finished <- err
	}()
	var id string
	select {
	case id = <-requestID:
	case <-time.After(time.Second):
		t.Fatal("relay read did not start")
	}
	release, err := hub.reserveNodeUpgrade("jump")
	if err != nil {
		t.Fatalf("active downstream relay blocked jump upgrade: %v", err)
	}
	defer release()
	conn.pendingMu.Lock()
	response := conn.pending[id]
	conn.pendingMu.Unlock()
	response <- &proto.Message{OK: true, Data: json.RawMessage(`{"data":""}`)}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("existing relay read failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("relay read did not finish")
	}
	if _, err := hub.CallT("jump", proto.ActionStart, "app", nil, time.Second); err == nil {
		t.Fatal("service mutation ran while jump Agent was reserved")
	}
}

func TestUpgradeReservationEndsWhenExpectedAgentRegisters(t *testing.T) {
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	old := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	hub.registerConn(proto.NodeInfo{ID: "n", Version: "1.0"}, old, "127.0.0.1")
	release, err := hub.reserveNodeUpgrade("n")
	if err != nil {
		t.Fatal(err)
	}
	hub.expectUpgradedAgent("n", "2.0", old)
	sameVersion := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	hub.registerConn(proto.NodeInfo{ID: "n", Version: "1.0"}, sameVersion, "127.0.0.1")
	if !hub.nodeUpgrading("n") {
		t.Fatal("reconnect of the old version ended the upgrade reservation")
	}
	upgraded := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	hub.registerConn(proto.NodeInfo{ID: "n", Version: "2.0"}, upgraded, "127.0.0.1")
	if hub.nodeUpgrading("n") {
		t.Fatal("reservation outlived the upgraded Agent's registration")
	}
	done, err := hub.beginNodeMutation("n")
	if err != nil {
		t.Fatalf("mutation right after upgrade refused: %v", err)
	}
	done()
	next, err := hub.reserveNodeUpgrade("n")
	if err != nil {
		t.Fatal(err)
	}
	release() // the first upgrade's late cleanup must not end the second one
	if !hub.nodeUpgrading("n") {
		t.Fatal("stale release removed a newer reservation")
	}
	next()
	if hub.nodeUpgrading("n") {
		t.Fatal("reservation not released")
	}
}
