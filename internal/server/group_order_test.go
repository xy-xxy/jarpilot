package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func groupOrderIDs(t *testing.T, h *Hub) []string {
	t.Helper()
	ids := []string{}
	for _, group := range requireNodeGroups(t, h) {
		ids = append(ids, group.ID)
	}
	return ids
}

func requireGroupOrder(t *testing.T, h *Hub, want ...string) {
	t.Helper()
	if got := groupOrderIDs(t, h); !reflect.DeepEqual(got, want) {
		t.Fatalf("group order=%v want=%v", got, want)
	}
}

func TestNodeGroupOrderPersistenceCRUDAndIndependentNodeOrder(t *testing.T) {
	h := groupTestHub(t, "one", "two")
	a := createTestNodeGroup(t, h, "A")
	b := createTestNodeGroup(t, h, "B")
	c := createTestNodeGroup(t, h, "C")
	if err := h.SetNodeOrder("", []string{"two", "one"}); err != nil {
		t.Fatal(err)
	}
	requested := []string{c.ID, a.ID, b.ID}
	if err := h.SetNodeGroupOrder(requested); err != nil {
		t.Fatal(err)
	}
	requested[0] = "caller changed slice"
	requireGroupOrder(t, h, c.ID, a.ID, b.ID)
	requireNodeOrder(t, h, "", "two", "one")
	if err := h.RenameNodeGroup(c.ID, "Z"); err != nil {
		t.Fatal(err)
	}
	d := createTestNodeGroup(t, h, "000 new group")
	requireGroupOrder(t, h, c.ID, a.ID, b.ID, d.ID)
	if err := h.SetNodeOrder("", []string{"one", "two"}); err != nil {
		t.Fatal(err)
	}
	requireGroupOrder(t, h, c.ID, a.ID, b.ID, d.ID)
	if err := h.SetNodeGroup("one", b.ID); err != nil {
		t.Fatal(err)
	}
	requireGroupOrder(t, h, c.ID, a.ID, b.ID, d.ID)
	if err := h.DeleteNodeGroup(a.ID); err != nil {
		t.Fatal(err)
	}
	requireGroupOrder(t, h, c.ID, b.ID, d.ID)
	restarted := NewHub("token", h.statePath)
	requireGroupOrder(t, restarted, c.ID, b.ID, d.ID)
	if !reflect.DeepEqual(h.nodeOrders, restarted.nodeOrders) || !reflect.DeepEqual(h.nodeGroups, restarted.nodeGroups) {
		t.Fatal("group ordering lost independent node order or membership")
	}
	if err := restarted.SetNodeGroupOrder([]string{}); err != nil {
		t.Fatal(err)
	}
	requireGroupOrder(t, restarted, d.ID, b.ID, c.ID)
	requireGroupOrder(t, NewHub("token", h.statePath), d.ID, b.ID, c.ID)
}

func TestNodeGroupOrderValidationAndFailedSave(t *testing.T) {
	h := groupTestHub(t, "one")
	a := createTestNodeGroup(t, h, "A")
	b := createTestNodeGroup(t, h, "B")
	if err := h.SetNodeGroupOrder([]string{b.ID, a.ID}); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{{a.ID}, {a.ID, "missing"}} {
		if err := h.SetNodeGroupOrder(ids); !errors.Is(err, errNodeGroupOrderMembersChanged) {
			t.Fatalf("stale group membership did not conflict: %v", err)
		}
	}
	for _, ids := range [][]string{{"", a.ID}, {a.ID, a.ID}} {
		if err := h.SetNodeGroupOrder(ids); err == nil || errors.Is(err, errNodeGroupOrderMembersChanged) {
			t.Fatalf("invalid group IDs not rejected: %v", err)
		}
	}
	before, err := os.ReadFile(h.groupStatePath)
	if err != nil {
		t.Fatal(err)
	}
	path := h.groupStatePath
	groups := copyNodeGroupMap(h.groups)
	h.groupStatePath = filepath.Join(t.TempDir(), "missing", "node_groups.json")
	operations := []func() error{
		func() error { return h.SetNodeGroupOrder([]string{a.ID, b.ID}) },
		func() error { return h.SetNodeGroupOrder([]string{}) },
		func() error { _, err := h.CreateNodeGroup("C"); return err },
		func() error { return h.DeleteNodeGroup(a.ID) },
		func() error { return h.RenameNodeGroup(a.ID, "Changed") },
		func() error { return h.SetNodeOrder("", []string{"one"}) },
	}
	for _, operation := range operations {
		if err := operation(); err == nil {
			t.Fatal("failed persistence reported success")
		}
		requireGroupOrder(t, h, b.ID, a.ID)
		if !reflect.DeepEqual(groups, h.groups) {
			t.Fatal("failed operation published group definitions")
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed operation changed committed metadata")
	}
}

func TestNodeGroupOrderCorruptMetadataIsNotOverwritten(t *testing.T) {
	h := groupTestHub(t, "one")
	a := createTestNodeGroup(t, h, "A")
	b := createTestNodeGroup(t, h, "B")
	for _, ids := range [][]string{{""}, {"missing"}, {a.ID, a.ID}, {a.ID}} {
		state := persistedNodeGroups{Version: 2, Groups: []NodeGroup{a, b}, Assignments: map[string]string{}, Orders: map[string][]string{}, GroupOrder: ids}
		data, _ := json.Marshal(state)
		if err := os.WriteFile(h.groupStatePath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		broken := NewHub("token", h.statePath)
		if _, err := broken.NodeGroups(); err == nil {
			t.Fatal("corrupt group order was accepted")
		}
		if err := broken.SetNodeGroupOrder([]string{}); err == nil {
			t.Fatal("reset overwrote corrupt group order")
		}
		current, _ := os.ReadFile(h.groupStatePath)
		if !bytes.Equal(current, data) {
			t.Fatal("corrupt data changed")
		}
	}
	legacy := []byte(`{"version":1,"groups":[],"assignments":{},"group_order":[]}`)
	if err := os.WriteFile(h.groupStatePath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHub("token", h.statePath).NodeGroups(); err == nil {
		t.Fatal("version 1 with explicit new group order field was accepted")
	}
}

func TestNodeGroupOrderConcurrentNodeAndGroupSaves(t *testing.T) {
	h := groupTestHub(t, "one", "two")
	a := createTestNodeGroup(t, h, "A")
	b := createTestNodeGroup(t, h, "B")
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			ids := []string{a.ID, b.ID}
			if i%2 != 0 {
				ids = []string{b.ID, a.ID}
			}
			if err := h.SetNodeGroupOrder(ids); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			ids := []string{"one", "two"}
			if i%2 != 0 {
				ids = []string{"two", "one"}
			}
			if err := h.SetNodeOrder("", ids); err != nil {
				errCh <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	requireGroupOrder(t, h, b.ID, a.ID)
	requireNodeOrder(t, h, "", "two", "one")
	restarted := NewHub("token", h.statePath)
	requireGroupOrder(t, restarted, b.ID, a.ID)
	requireNodeOrder(t, restarted, "", "two", "one")
}

func TestNodeGroupOrderAPI(t *testing.T) {
	hub := groupTestHub(t, "one")
	a := createTestNodeGroup(t, hub, "A")
	b := createTestNodeGroup(t, hub, "B")
	paths := NewPaths(filepath.Dir(hub.statePath))
	handler := NewHandler(hub, &Config{UIPassword: "admin", ViewerPassword: "viewer"}, paths, nil)
	call := func(method, body, pass, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.example/api/node-groups/group-order", strings.NewReader(body))
		if pass != "" {
			r.SetBasicAuth("u", pass)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	valid, _ := json.Marshal(map[string]any{"group_ids": []string{b.ID, a.ID}})
	for _, tc := range []struct {
		pass, origin string
		status       int
	}{{"viewer", "", 403}, {"", "", 401}, {"admin", "https://evil.example", 403}} {
		if w := call("POST", string(valid), tc.pass, tc.origin); w.Code != tc.status {
			t.Fatalf("permission status=%d want=%d", w.Code, tc.status)
		}
	}
	if w := call("GET", "", "admin", ""); w.Code != 405 {
		t.Fatal("group ordering accepted GET")
	}
	if w := call("POST", string(valid), "admin", ""); w.Code != 200 {
		t.Fatalf("group sort failed: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{`{}`, `{"group_ids":null}`, `{"group_ids":"bad"}`, `{"group_ids":[""]}`, `{"group_ids":[]} {}`, `{"group_ids":[],"extra":true}`} {
		if w := call("POST", body, "admin", ""); w.Code != 400 {
			t.Fatalf("malformed group order accepted: %s %d", body, w.Code)
		}
		requireGroupOrder(t, hub, b.ID, a.ID)
	}
	for _, ids := range [][]string{{a.ID}, {a.ID, "unknown"}} {
		body, _ := json.Marshal(map[string]any{"group_ids": ids})
		if w := call("POST", string(body), "admin", ""); w.Code != 409 {
			t.Fatalf("stale groups did not conflict: %d", w.Code)
		}
	}
	r := httptest.NewRequest("GET", "/api/node-groups", nil)
	r.SetBasicAuth("u", "viewer")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var listed struct {
		Groups []NodeGroup `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || len(listed.Groups) != 2 || listed.Groups[0].ID != b.ID {
		t.Fatalf("GET did not expose persisted group order: %s %v", w.Body.String(), err)
	}
	if w := call("POST", `{"group_ids":[]}`, "admin", ""); w.Code != 200 {
		t.Fatalf("explicit group reset failed: %d", w.Code)
	}
	requireGroupOrder(t, hub, a.ID, b.ID)
}
