package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func groupTestHub(t *testing.T, ids ...string) *Hub {
	t.Helper()
	state := filepath.Join(t.TempDir(), "nodes.json")
	list := []persistedNode{}
	for _, id := range ids {
		list = append(list, persistedNode{Info: proto.NodeInfo{ID: id, Name: "node-" + id}, LastSeen: time.Now()})
	}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return NewHub("token", state)
}

func requireNodeGroups(t *testing.T, h *Hub) []NodeGroup {
	t.Helper()
	groups, err := h.NodeGroups()
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

func createTestNodeGroup(t *testing.T, h *Hub, name string) NodeGroup {
	t.Helper()
	group, err := h.CreateNodeGroup(name)
	if err != nil {
		t.Fatal(err)
	}
	return group
}

func groupOfNode(t *testing.T, h *Hub, id string) NodeView {
	t.Helper()
	for _, node := range h.Nodes() {
		if node.ID == id {
			return node
		}
	}
	t.Fatalf("node %q missing", id)
	return NodeView{}
}

func testGroupConn() *agentConn {
	return &agentConn{pending: map[string]chan *proto.Message{}, writeFn: func(*proto.Message) error { return nil }, closeFn: func() {}}
}

func TestNodeGroupsLegacyNodesRemainInRoot(t *testing.T) {
	h := groupTestHub(t, "one", "two")
	before, err := os.ReadFile(h.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if groups := requireNodeGroups(t, h); groups == nil || len(groups) != 0 {
		t.Fatalf("initial groups = %#v", groups)
	}
	for _, node := range h.Nodes() {
		if node.GroupID != "" || node.Online {
			t.Fatalf("legacy node not offline/root: %#v", node)
		}
	}
	if _, err := os.Stat(h.groupStatePath); !os.IsNotExist(err) {
		t.Fatal("read-only loading unexpectedly created metadata")
	}
	group := createTestNodeGroup(t, h, "  生产环境  ")
	if group.Name != "生产环境" || !nodeGroupIDRe.MatchString(group.ID) {
		t.Fatalf("invalid normalized group: %#v", group)
	}
	if err := h.SetNodeGroup("one", group.ID); err != nil {
		t.Fatal(err)
	}
	if got := groupOfNode(t, h, "one").GroupID; got != group.ID {
		t.Fatalf("assignment = %q", got)
	}
	after, err := os.ReadFile(h.statePath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("group changes rewrote the legacy nodes.json array")
	}
	var list []persistedNode
	if err := json.Unmarshal(after, &list); err != nil || len(list) != 2 {
		t.Fatalf("legacy array no longer readable: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(h.groupStatePath)
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("group metadata permissions are not private: %v %v", info, err)
		}
	}
}

func TestNodeGroupsCRUDAndDeleteReturnsEveryMemberToRoot(t *testing.T) {
	h := groupTestHub(t, "one", "two", "three")
	a := createTestNodeGroup(t, h, "B group")
	b := createTestNodeGroup(t, h, "A group")
	empty := createTestNodeGroup(t, h, "Empty group")
	if got := requireNodeGroups(t, h); got[0].ID != b.ID || got[1].ID != a.ID {
		t.Fatalf("group list not sorted: %#v", got)
	}
	for _, id := range []string{"one", "two"} {
		if err := h.SetNodeGroup(id, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SetNodeGroup("three", b.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.RenameNodeGroup(a.ID, "  Renamed  "); err != nil {
		t.Fatal(err)
	}
	if h.groups[a.ID] != "Renamed" || groupOfNode(t, h, "one").GroupID != a.ID {
		t.Fatal("rename changed stable assignment or failed to trim")
	}
	if err := h.DeleteNodeGroup(a.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two"} {
		if groupOfNode(t, h, id).GroupID != "" {
			t.Fatal("deleted group's node remained assigned")
		}
	}
	if groupOfNode(t, h, "three").GroupID != b.ID {
		t.Fatal("deleting another group affected membership")
	}
	if err := h.SetNodeGroup("three", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.nodeGroups["three"]; ok {
		t.Fatal("root assignment should not be stored")
	}
	restarted := NewHub("token", h.statePath)
	if !reflect.DeepEqual(requireNodeGroups(t, h), requireNodeGroups(t, restarted)) || restarted.groups[empty.ID] != empty.Name {
		t.Fatal("empty or renamed groups lost on restart")
	}
	for _, node := range restarted.Nodes() {
		if node.GroupID != "" {
			t.Fatal("root assignments did not persist")
		}
	}
	returned := requireNodeGroups(t, h)
	returned[0].Name = "tampered caller slice"
	if requireNodeGroups(t, h)[0].Name == returned[0].Name {
		t.Fatal("NodeGroups exposed mutable internal state")
	}
}

func TestNodeGroupsValidation(t *testing.T) {
	h := groupTestHub(t, "one")
	a := createTestNodeGroup(t, h, "Production")
	b := createTestNodeGroup(t, h, strings.Repeat("中", 64))
	for _, name := range []string{"", "  ", "根目录", " 根目录 ", "bad\nname", "\ttrimmed", "bad\x7fname", strings.Repeat("中", 65), string([]byte{0xff})} {
		if _, err := h.CreateNodeGroup(name); err == nil {
			t.Errorf("accepted invalid name %q", name)
		}
		if err := h.RenameNodeGroup(a.ID, name); err == nil {
			t.Errorf("rename accepted invalid name %q", name)
		}
	}
	if _, err := h.CreateNodeGroup(" Production "); err == nil {
		t.Fatal("accepted duplicate trimmed name")
	}
	if err := h.RenameNodeGroup(b.ID, "Production"); err == nil {
		t.Fatal("rename accepted another group's name")
	}
	for _, id := range []string{"", "missing-group"} {
		if err := h.RenameNodeGroup(id, "Renamed"); err == nil {
			t.Errorf("renamed implicit root/unknown ID %q", id)
		}
		if err := h.DeleteNodeGroup(id); err == nil {
			t.Errorf("deleted implicit root/unknown ID %q", id)
		}
	}
	if err := h.SetNodeGroup("missing-node", a.ID); err == nil {
		t.Fatal("assigned unknown node")
	}
	if err := h.SetNodeGroup("one", "missing-group"); err == nil {
		t.Fatal("assigned unknown group")
	}
	if len(requireNodeGroups(t, h)) != 2 || groupOfNode(t, h, "one").GroupID != "" {
		t.Fatal("invalid operations changed state")
	}
}

func TestNodeGroupsSurviveOnlineOfflineReconnectAndRestart(t *testing.T) {
	h := groupTestHub(t, "one")
	group := createTestNodeGroup(t, h, "Persistent group")
	if err := h.SetNodeGroup("one", group.ID); err != nil {
		t.Fatal(err)
	}
	oldCleanup := h.registerConn(proto.NodeInfo{ID: "one", Name: "new agent name"}, testGroupConn(), "192.0.2.1")
	if node := groupOfNode(t, h, "one"); !node.Online || node.GroupID != group.ID {
		t.Fatalf("registration lost controller assignment: %#v", node)
	}
	if err := h.SetNodeGroup("one", ""); err != nil {
		t.Fatal(err)
	}
	if err := h.SetNodeGroup("one", group.ID); err != nil {
		t.Fatal(err)
	}
	newCleanup := h.registerConn(proto.NodeInfo{ID: "one", Name: "replacement connection"}, testGroupConn(), "192.0.2.2")
	oldCleanup()
	if node := groupOfNode(t, h, "one"); !node.Online || node.GroupID != group.ID {
		t.Fatal("stale cleanup lost new registration or group")
	}
	newCleanup()
	if node := groupOfNode(t, h, "one"); node.Online || node.GroupID != group.ID {
		t.Fatal("going offline lost group")
	}
	restarted := NewHub("token", h.statePath)
	if node := groupOfNode(t, restarted, "one"); node.Online || node.GroupID != group.ID || node.Name != "replacement connection" {
		t.Fatalf("restart did not restore node/group: %#v", node)
	}
}

func TestNodeGroupsRemovedAndUnknownNodesKeepAssignments(t *testing.T) {
	h := groupTestHub(t, "one")
	group := createTestNodeGroup(t, h, "Remembered")
	if err := h.SetNodeGroup("one", group.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveNode("one"); err != nil {
		t.Fatal(err)
	}
	if len(h.Nodes()) != 0 || h.nodeGroups["one"] != group.ID {
		t.Fatal("removal should hide node while retaining separate metadata")
	}
	restarted := NewHub("token", h.statePath)
	cleanup := restarted.registerConn(proto.NodeInfo{ID: "one", Name: "returns"}, testGroupConn(), "")
	if groupOfNode(t, restarted, "one").GroupID != group.ID {
		t.Fatal("stable node ID did not recover its group")
	}
	cleanup()
	if err := restarted.RemoveNode("one"); err != nil {
		t.Fatal(err)
	}
	if err := restarted.DeleteNodeGroup(group.ID); err != nil {
		t.Fatal(err)
	}
	if _, exists := restarted.nodeGroups["one"]; exists {
		t.Fatal("group deletion failed to remove hidden assignments")
	}
	// A damaged legacy node list must not cause group metadata to discard IDs.
	h = groupTestHub(t, "one")
	group = createTestNodeGroup(t, h, "Legacy recovery")
	if err := h.SetNodeGroup("one", group.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.statePath, []byte("broken nodes list"), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted = NewHub("token", h.statePath)
	if len(restarted.Nodes()) != 0 || restarted.nodeGroups["one"] != group.ID {
		t.Fatal("unavailable node list dropped group metadata")
	}
}

func TestNodeGroupsFailedWriteDoesNotPublishCandidate(t *testing.T) {
	for _, operation := range []string{"create", "rename", "delete", "assign", "root"} {
		t.Run(operation, func(t *testing.T) {
			h := groupTestHub(t, "one")
			a := createTestNodeGroup(t, h, "Original")
			b := createTestNodeGroup(t, h, "Other")
			if err := h.SetNodeGroup("one", a.ID); err != nil {
				t.Fatal(err)
			}
			groups, assignments := copyNodeGroupMap(h.groups), copyNodeGroupMap(h.nodeGroups)
			path := h.groupStatePath
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// Missing parent reliably fails even for privileged test users.
			h.groupStatePath = filepath.Join(t.TempDir(), "missing-parent", "node_groups.json")
			switch operation {
			case "create":
				_, err = h.CreateNodeGroup("New")
			case "rename":
				err = h.RenameNodeGroup(a.ID, "Renamed")
			case "delete":
				err = h.DeleteNodeGroup(a.ID)
			case "assign":
				err = h.SetNodeGroup("one", b.ID)
			case "root":
				err = h.SetNodeGroup("one", "")
			}
			if err == nil || !strings.Contains(err.Error(), "保存节点分组失败") {
				t.Fatalf("write failure not reported: %v", err)
			}
			if !reflect.DeepEqual(groups, h.groups) || !reflect.DeepEqual(assignments, h.nodeGroups) {
				t.Fatal("failed persistence changed memory")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed update corrupted committed metadata")
			}
			restarted := NewHub("token", h.statePath)
			if !reflect.DeepEqual(groups, restarted.groups) || !reflect.DeepEqual(assignments, restarted.nodeGroups) {
				t.Fatal("restart lost metadata after failed mutation")
			}
		})
	}
}

func TestNodeGroupsInvalidStorageIsReportedAndNeverOverwritten(t *testing.T) {
	id := strings.Repeat("a", 32)
	for _, data := range []string{
		`not json`, `null`, `{"version":3,"groups":[],"assignments":{}}`,
		`{"version":1,"groups":[],"assignments":{"node":"unknown"}}`,
		`{"version":1,"groups":[{"id":"bad","name":"name"}],"assignments":{}}`,
		fmt.Sprintf(`{"version":1,"groups":[{"id":%q,"name":"根目录"}],"assignments":{}}`, id),
		fmt.Sprintf(`{"version":1,"groups":[{"id":%q,"name":"name"},{"id":%q,"name":"second"}],"assignments":{}}`, id, id),
		`{"version":1,"groups":[],"assignments":{},"future_field":true}`,
		`{"version":1,"groups":[],"assignments":{}} {}`,
	} {
		t.Run(data, func(t *testing.T) {
			h := groupTestHub(t, "one")
			if err := os.WriteFile(h.groupStatePath, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			h = NewHub("token", h.statePath)
			if _, err := h.NodeGroups(); err == nil {
				t.Fatal("invalid metadata looked like a successful empty list")
			}
			if _, err := h.CreateNodeGroup("would overwrite"); err == nil {
				t.Fatal("invalid metadata was overwritten by mutation")
			}
			if groupOfNode(t, h, "one").GroupID != "" {
				t.Fatal("invalid metadata assigned a node")
			}
			actual, err := os.ReadFile(h.groupStatePath)
			if err != nil || string(actual) != data {
				t.Fatal("invalid metadata was not preserved")
			}
		})
	}
	t.Run("directory", func(t *testing.T) {
		h := groupTestHub(t, "one")
		if err := os.Mkdir(h.groupStatePath, 0o700); err != nil {
			t.Fatal(err)
		}
		h = NewHub("token", h.statePath)
		if _, err := h.NodeGroups(); err == nil {
			t.Fatal("metadata directory not reported as failure")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		h := groupTestHub(t, "one")
		outside := filepath.Join(t.TempDir(), "outside.json")
		const data = `{"version":1,"groups":[],"assignments":{}}`
		if err := os.WriteFile(outside, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, h.groupStatePath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink fixture unavailable: %v", err)
			}
			t.Fatal(err)
		}
		if _, err := h.CreateNodeGroup("blocked link"); err == nil {
			t.Fatal("writer accepted metadata symlink")
		}
		if actual, err := os.ReadFile(outside); err != nil || string(actual) != data {
			t.Fatal("metadata symlink changed outside file")
		}
		h = NewHub("token", h.statePath)
		if _, err := h.NodeGroups(); err == nil {
			t.Fatal("loader followed metadata symlink")
		}
	})
}

func TestNodeGroupsConcurrentMutationsRemainConsistent(t *testing.T) {
	const count = 16
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("node-%d", i)
	}
	h := groupTestHub(t, ids...)
	var wg sync.WaitGroup
	errors := make(chan error, count)
	for i := 0; i < count; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			group, err := h.CreateNodeGroup(fmt.Sprintf("Group-%02d", i))
			if err == nil {
				err = h.SetNodeGroup(ids[i], group.ID)
			}
			if err == nil {
				_, err = h.NodeGroups()
				_ = h.Nodes()
			}
			if err == nil {
				err = h.RenameNodeGroup(group.ID, fmt.Sprintf("Renamed-%02d", i))
			}
			if err == nil && i%2 == 0 {
				err = h.DeleteNodeGroup(group.ID)
			}
			errors <- err
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(requireNodeGroups(t, h)) != count/2 {
		t.Fatal("concurrent updates lost group changes")
	}
	for i, id := range ids {
		groupID := groupOfNode(t, h, id).GroupID
		if i%2 == 0 && groupID != "" || i%2 != 0 && h.groups[groupID] != fmt.Sprintf("Renamed-%02d", i) {
			t.Fatalf("inconsistent concurrent assignment for %s", id)
		}
	}
	restarted := NewHub("token", h.statePath)
	if !reflect.DeepEqual(h.groups, restarted.groups) || !reflect.DeepEqual(h.nodeGroups, restarted.nodeGroups) {
		t.Fatal("disk state differs from published concurrent result")
	}
	entries, err := os.ReadDir(filepath.Dir(h.groupStatePath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".node-groups-") {
			t.Fatal("atomic save left temporary files")
		}
	}
}
