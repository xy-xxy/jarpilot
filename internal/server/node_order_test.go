package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"jarpilot/internal/proto"
)

func orderedGroupIDs(h *Hub, groupID string) []string {
	ids := []string{}
	for _, node := range h.Nodes() {
		if node.GroupID == groupID {
			ids = append(ids, node.ID)
		}
	}
	return ids
}

func requireNodeOrder(t *testing.T, h *Hub, groupID string, want ...string) {
	t.Helper()
	if got := orderedGroupIDs(h, groupID); !reflect.DeepEqual(got, want) {
		t.Fatalf("group %q order=%v want=%v", groupID, got, want)
	}
}

func TestNodeOrderPersistenceResetAndStableGroupSlots(t *testing.T) {
	h := groupTestHub(t, "a", "m", "z")
	group := createTestNodeGroup(t, h, "Custom")
	for _, id := range []string{"a", "z"} {
		if err := h.SetNodeGroup(id, group.ID); err != nil {
			t.Fatal(err)
		}
	}
	requested := []string{"z", "a"}
	if err := h.SetNodeOrder(group.ID, requested); err != nil {
		t.Fatal(err)
	}
	requested[0] = "caller changed slice"
	for i := 0; i < 30; i++ {
		requireNodeOrder(t, h, group.ID, "z", "a")
		all := h.Nodes()
		if all[0].ID != "z" || all[1].ID != "m" || all[2].ID != "a" {
			t.Fatal("cross-group ordering is not stable or overwrote another group's slot")
		}
	}
	restarted := NewHub("token", h.statePath)
	requireNodeOrder(t, restarted, group.ID, "z", "a")
	if err := restarted.RenameNodeGroup(group.ID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	requireNodeOrder(t, restarted, group.ID, "z", "a")
	createTestNodeGroup(t, restarted, "Empty")
	requireNodeOrder(t, restarted, group.ID, "z", "a")
	if err := restarted.SetNodeOrder(group.ID, []string{}); err != nil {
		t.Fatal(err)
	}
	requireNodeOrder(t, restarted, group.ID, "a", "z")
	requireNodeOrder(t, NewHub("token", h.statePath), group.ID, "a", "z")
}

func TestNodeOrderNewNodesReconnectAndHiddenPositions(t *testing.T) {
	h := groupTestHub(t, "a", "b", "c")
	if err := h.SetNodeOrder("", []string{"c", "b", "a"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"d", "e"} {
		cleanup := h.registerConn(proto.NodeInfo{ID: id, Name: "earliest-" + id}, testGroupConn(), "")
		cleanup()
	}
	requireNodeOrder(t, h, "", "c", "b", "a", "d", "e")
	h = NewHub("token", h.statePath)
	requireNodeOrder(t, h, "", "c", "b", "a", "d", "e")
	cleanup := h.registerConn(proto.NodeInfo{ID: "a", Name: "renamed earliest"}, testGroupConn(), "")
	cleanup()
	requireNodeOrder(t, h, "", "c", "b", "a", "d", "e")
	if err := h.RemoveNode("b"); err != nil {
		t.Fatal(err)
	}
	if err := h.SetNodeOrder("", []string{"e", "d", "a", "c"}); err != nil {
		t.Fatal(err)
	}
	requireNodeOrder(t, h, "", "e", "d", "a", "c")
	h = NewHub("token", h.statePath)
	cleanup = h.registerConn(proto.NodeInfo{ID: "b", Name: "returned"}, testGroupConn(), "")
	cleanup()
	requireNodeOrder(t, h, "", "e", "b", "d", "a", "c")
}

func TestNodeOrderGroupMovesAndDeletionPreserveOtherOrders(t *testing.T) {
	h := groupTestHub(t, "a", "b", "c", "d", "e")
	group := createTestNodeGroup(t, h, "Custom")
	for _, id := range []string{"d", "e"} {
		if err := h.SetNodeGroup(id, group.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SetNodeOrder("", []string{"c", "b", "a"}); err != nil {
		t.Fatal(err)
	}
	if err := h.SetNodeOrder(group.ID, []string{"e", "d"}); err != nil {
		t.Fatal(err)
	}
	if err := h.SetNodeGroup("b", group.ID); err != nil {
		t.Fatal(err)
	}
	requireNodeOrder(t, h, "", "c", "a")
	requireNodeOrder(t, h, group.ID, "e", "d", "b")
	if err := h.SetNodeGroup("b", ""); err != nil {
		t.Fatal(err)
	}
	requireNodeOrder(t, h, "", "c", "a", "b")
	requireNodeOrder(t, h, group.ID, "e", "d")
	if err := h.DeleteNodeGroup(group.ID); err != nil {
		t.Fatal(err)
	}
	requireNodeOrder(t, h, "", "c", "a", "b", "e", "d")
	requireNodeOrder(t, NewHub("token", h.statePath), "", "c", "a", "b", "e", "d")
	if _, exists := h.nodeOrders[group.ID]; exists {
		t.Fatal("deleted group left an invalid order entry")
	}
}

func TestNodeOrderRejectsStaleMembershipWithoutChangingState(t *testing.T) {
	h := groupTestHub(t, "a", "b", "c")
	group := createTestNodeGroup(t, h, "Custom")
	if err := h.SetNodeGroup("c", group.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.SetNodeOrder("", []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{{"a"}, {"a", "b", "c"}, {"a", "missing"}} {
		if err := h.SetNodeOrder("", ids); !errors.Is(err, errNodeOrderMembersChanged) {
			t.Fatalf("stale membership did not return conflict: %v", err)
		}
	}
	for _, ids := range [][]string{{"a", "a"}, {"", "a"}} {
		if err := h.SetNodeOrder("", ids); err == nil || errors.Is(err, errNodeOrderMembersChanged) {
			t.Fatalf("invalid IDs were not rejected as validation error: %v", err)
		}
	}
	if err := h.SetNodeOrder("missing-group", []string{}); err == nil {
		t.Fatal("reset accepted an unknown group")
	}
	requireNodeOrder(t, h, "", "b", "a")
}

func TestNodeOrderFailedWritesDoNotPublishAnyMetadata(t *testing.T) {
	for _, action := range []string{"order", "reset", "move", "delete", "rename"} {
		t.Run(action, func(t *testing.T) {
			h := groupTestHub(t, "a", "b", "c")
			group := createTestNodeGroup(t, h, "Custom")
			if err := h.SetNodeGroup("c", group.ID); err != nil {
				t.Fatal(err)
			}
			if err := h.SetNodeOrder("", []string{"b", "a"}); err != nil {
				t.Fatal(err)
			}
			if err := h.SetNodeOrder(group.ID, []string{"c"}); err != nil {
				t.Fatal(err)
			}
			groups, assignments, orders := copyNodeGroupMap(h.groups), copyNodeGroupMap(h.nodeGroups), copyNodeOrders(h.nodeOrders)
			oldPath := h.groupStatePath
			before, err := os.ReadFile(oldPath)
			if err != nil {
				t.Fatal(err)
			}
			h.groupStatePath = filepath.Join(t.TempDir(), "missing", "node_groups.json")
			switch action {
			case "order":
				err = h.SetNodeOrder("", []string{"a", "b"})
			case "reset":
				err = h.SetNodeOrder("", []string{})
			case "move":
				err = h.SetNodeGroup("b", group.ID)
			case "delete":
				err = h.DeleteNodeGroup(group.ID)
			case "rename":
				err = h.RenameNodeGroup(group.ID, "Renamed")
			}
			if err == nil || !reflect.DeepEqual(groups, h.groups) || !reflect.DeepEqual(assignments, h.nodeGroups) || !reflect.DeepEqual(orders, h.nodeOrders) {
				t.Fatalf("failed %s changed metadata: %v", action, err)
			}
			after, err := os.ReadFile(oldPath)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed save damaged committed file")
			}
		})
	}
	t.Run("registration", func(t *testing.T) {
		h := groupTestHub(t, "a", "b")
		if err := h.SetNodeOrder("", []string{"b", "a"}); err != nil {
			t.Fatal(err)
		}
		orders := copyNodeOrders(h.nodeOrders)
		h.groupStatePath = filepath.Join(t.TempDir(), "missing", "node_groups.json")
		cleanup := h.registerConn(proto.NodeInfo{ID: "new", Name: "earliest"}, testGroupConn(), "")
		defer cleanup()
		if !reflect.DeepEqual(orders, h.nodeOrders) || !groupOfNode(t, h, "new").Online {
			t.Fatal("failed order persistence prevented registration or published unsaved order")
		}
		requireNodeOrder(t, h, "", "b", "a", "new")
	})
}

func TestNodeOrderMetadataVersionCompatibilityAndValidation(t *testing.T) {
	h := groupTestHub(t, "a", "b")
	if err := os.WriteFile(h.groupStatePath, []byte(`{"version":1,"groups":[],"assignments":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h = NewHub("token", h.statePath)
	requireNodeOrder(t, h, "", "a", "b")
	if err := h.SetNodeOrder("", []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	var state persistedNodeGroups
	data, _ := os.ReadFile(h.groupStatePath)
	if err := json.Unmarshal(data, &state); err != nil || state.Version != 2 || !reflect.DeepEqual(state.Orders[""], []string{"b", "a"}) {
		t.Fatalf("first manual save did not upgrade metadata: %+v %v", state, err)
	}
	for _, invalid := range []string{
		`{"version":1,"groups":[],"assignments":{},"orders":{}}`,
		`{"version":2,"groups":[],"assignments":{},"orders":{"missing":["a"]}}`,
		`{"version":2,"groups":[],"assignments":{},"orders":{"":["a","a"]}}`,
		`{"version":2,"groups":[],"assignments":{},"orders":{"":[""]}}`,
		`{"version":2,"groups":[],"assignments":{},"orders":{"":[12]}}`,
	} {
		if err := os.WriteFile(h.groupStatePath, []byte(invalid), 0o600); err != nil {
			t.Fatal(err)
		}
		broken := NewHub("token", h.statePath)
		if _, err := broken.NodeGroups(); err == nil {
			t.Fatal("corrupt order metadata looked valid")
		}
		if err := broken.SetNodeOrder("", []string{}); err == nil {
			t.Fatal("reset overwrote corrupt order metadata")
		}
		actual, _ := os.ReadFile(h.groupStatePath)
		if string(actual) != invalid {
			t.Fatal("corrupt metadata was replaced")
		}
	}
}

func TestNodeOrderConcurrentReorderAndMembershipChanges(t *testing.T) {
	h := groupTestHub(t, "a", "b", "c")
	group := createTestNodeGroup(t, h, "Moves")
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			ids := orderedGroupIDs(h, "")
			for a, b := 0, len(ids)-1; a < b; a, b = a+1, b-1 {
				ids[a], ids[b] = ids[b], ids[a]
			}
			if err := h.SetNodeOrder("", ids); err != nil && !errors.Is(err, errNodeOrderMembersChanged) {
				errs <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			id := group.ID
			if i%2 == 1 {
				id = ""
			}
			if err := h.SetNodeGroup("b", id); err != nil {
				errs <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	restarted := NewHub("token", h.statePath)
	if _, err := restarted.NodeGroups(); err != nil || !reflect.DeepEqual(h.nodeOrders, restarted.nodeOrders) || !reflect.DeepEqual(h.nodeGroups, restarted.nodeGroups) {
		t.Fatalf("concurrent updates produced invalid/lost persistence: %v", err)
	}
}

func TestNodeOrderAPIPermissionsValidationAndAudit(t *testing.T) {
	hub := groupTestHub(t, "a", "b")
	paths := NewPaths(filepath.Dir(hub.statePath))
	handler := NewHandler(hub, &Config{UIPassword: "admin", ViewerPassword: "viewer"}, paths, nil)
	call := func(method, body, password, origin string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://console.example/api/node-groups/order", strings.NewReader(body))
		if password != "" {
			r.SetBasicAuth("u", password)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	const valid = `{"group_id":"","node_ids":["b","a"]}`
	for _, tc := range []struct {
		password, origin string
		status           int
	}{{"viewer", "", 403}, {"", "", 401}, {"admin", "https://evil.example", 403}} {
		if w := call("POST", valid, tc.password, tc.origin); w.Code != tc.status {
			t.Fatalf("permission status=%d want=%d: %s", w.Code, tc.status, w.Body.String())
		}
	}
	if w := call("GET", "", "admin", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatal("sorting accepted GET")
	}
	if w := call("POST", valid, "admin", ""); w.Code != 200 {
		t.Fatalf("sort request: %d %s", w.Code, w.Body.String())
	}
	requireNodeOrder(t, hub, "", "b", "a")
	for _, body := range []string{`{}`, `{"group_id":""}`, `{"node_ids":[]}`, `{"group_id":null,"node_ids":[]}`, `{"group_id":"","node_ids":null}`, `{"group_id":"","node_ids":"bad"}`, `{"group_id":"","node_ids":["a","a"]}`, `{"group_id":"","node_ids":[]} {}`, `{"group_id":"","node_ids":[],"extra":true}`} {
		if w := call("POST", body, "admin", ""); w.Code != 400 {
			t.Fatalf("malformed sort accepted: %s %d", body, w.Code)
		}
		requireNodeOrder(t, hub, "", "b", "a")
	}
	if w := call("POST", `{"group_id":"","node_ids":["a"]}`, "admin", ""); w.Code != 409 {
		t.Fatalf("stale partial order status=%d", w.Code)
	}
	if w := call("POST", `{"group_id":"","node_ids":[]}`, "admin", ""); w.Code != 200 {
		t.Fatalf("explicit reset status=%d", w.Code)
	}
	requireNodeOrder(t, hub, "", "a", "b")
	found := false
	for _, entry := range NewAuditor(paths.AuditLog()).ReadLast(100) {
		if entry.Path == "/api/node-groups/order" && entry.Status == http.StatusOK {
			found = true
		}
	}
	if !found {
		t.Fatal("node order mutation missing from audit log")
	}
}
