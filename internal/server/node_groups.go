package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type NodeGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type persistedNodeGroups struct {
	Version     int                 `json:"version"`
	Groups      []NodeGroup         `json:"groups"`
	Assignments map[string]string   `json:"assignments"`
	Orders      map[string][]string `json:"orders"`
	GroupOrder  []string            `json:"group_order,omitempty"`
}

var nodeGroupIDRe = regexp.MustCompile(`^[a-f0-9]{32}$`)

func validNodeGroupName(name string) (string, error) {
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("分组名称不能包含控制字符或无效文字")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("分组名称不能为空")
	}
	if name == "根目录" {
		return "", fmt.Errorf("根目录是默认位置，不能用作自定义分组名称")
	}
	if utf8.RuneCountInString(name) > 64 {
		return "", fmt.Errorf("分组名称不能超过 64 个字符")
	}
	return name, nil
}

func sortedNodeGroups(groups map[string]string) []NodeGroup {
	list := make([]NodeGroup, 0, len(groups))
	for id, name := range groups {
		list = append(list, NodeGroup{ID: id, Name: name})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name == list[j].Name {
			return list[i].ID < list[j].ID
		}
		return list[i].Name < list[j].Name
	})
	return list
}

func (h *Hub) loadNodeGroups() {
	if h.statePath == "" {
		return
	}
	h.groupStatePath = filepath.Join(filepath.Dir(h.statePath), "node_groups.json")
	var groupOrder []string
	groups, assignments, orders, err := readNodeGroups(h.groupStatePath, &groupOrder)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		h.groupLoadErr = err
		log.Printf("读取节点分组 %s 失败（分组修改已暂停，避免覆盖原数据）: %v", h.groupStatePath, err)
		return
	}
	h.groups, h.nodeGroups, h.nodeOrders, h.groupOrder = groups, assignments, orders, groupOrder
}

func readNodeGroups(path string, groupOrder *[]string) (map[string]string, map[string]string, map[string][]string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, nil, fmt.Errorf("节点分组状态必须是普通文件，不能是符号链接或目录")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, err
	}
	var state persistedNodeGroups
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return nil, nil, nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, nil, nil, fmt.Errorf("节点分组状态含有多余或不完整的数据")
	}
	if state.Version != 1 && state.Version != 2 {
		return nil, nil, nil, fmt.Errorf("不支持的节点分组状态版本 %d", state.Version)
	}
	if state.Version == 1 && (state.Orders != nil || state.GroupOrder != nil) {
		return nil, nil, nil, fmt.Errorf("版本 1 的节点分组状态不能包含手动顺序")
	}
	groups, names := map[string]string{}, map[string]bool{}
	for _, group := range state.Groups {
		name, err := validNodeGroupName(group.Name)
		if err != nil || !nodeGroupIDRe.MatchString(group.ID) {
			return nil, nil, nil, fmt.Errorf("节点分组状态包含无效的分组 ID 或名称")
		}
		if _, exists := groups[group.ID]; exists || names[name] {
			return nil, nil, nil, fmt.Errorf("节点分组状态包含重复的 ID 或名称")
		}
		groups[group.ID], names[name] = name, true
	}
	assignments := map[string]string{}
	for nodeID, groupID := range state.Assignments {
		if nodeID == "" {
			return nil, nil, nil, fmt.Errorf("节点分组状态包含空节点 ID")
		}
		if groupID == "" {
			continue // The root group is implicit and needs no stored assignment.
		}
		if _, ok := groups[groupID]; !ok {
			return nil, nil, nil, fmt.Errorf("节点分组状态引用了不存在的分组")
		}
		// Preserve absent nodes: they can reconnect later with the same stable ID.
		assignments[nodeID] = groupID
	}
	orders := copyNodeOrders(state.Orders)
	for groupID, ids := range orders {
		if _, exists := groups[groupID]; groupID != "" && !exists {
			return nil, nil, nil, fmt.Errorf("节点顺序引用了不存在的分组")
		}
		seen := map[string]bool{}
		for _, nodeID := range ids {
			if nodeID == "" || seen[nodeID] || assignments[nodeID] != groupID {
				return nil, nil, nil, fmt.Errorf("节点顺序包含空 ID、重复 ID 或跨组节点")
			}
			seen[nodeID] = true
		}
	}
	seenGroups := map[string]bool{}
	for _, id := range state.GroupOrder {
		if _, exists := groups[id]; !exists || id == "" || seenGroups[id] {
			return nil, nil, nil, fmt.Errorf("分组顺序包含未知、重复或根目录 ID")
		}
		seenGroups[id] = true
	}
	if len(state.GroupOrder) > 0 && len(seenGroups) != len(groups) {
		return nil, nil, nil, fmt.Errorf("分组顺序未包含全部自定义分组")
	}
	if groupOrder != nil {
		*groupOrder = append([]string{}, state.GroupOrder...)
	}
	return groups, assignments, orders, nil
}

func copyNodeGroupMap(source map[string]string) map[string]string {
	copy := make(map[string]string, len(source))
	for key, value := range source {
		copy[key] = value
	}
	return copy
}

// Caller holds h.mu. Publish neither map until the complete metadata file has
// been written and atomically replaced, so failed writes never change the UI state.
func (h *Hub) commitNodeGroupsLocked(groups, assignments map[string]string, orders map[string][]string, reorderedGroups ...[]string) error {
	if h.groupLoadErr != nil {
		return fmt.Errorf("节点分组状态读取失败，请修复 %s 后重启控制端: %w", h.groupStatePath, h.groupLoadErr)
	}
	if h.groupStatePath == "" {
		return fmt.Errorf("未配置节点分组存储路径")
	}
	groupOrder := append([]string{}, h.groupOrder...)
	if len(reorderedGroups) > 0 {
		groupOrder = append([]string{}, reorderedGroups[0]...)
	}
	data, err := json.MarshalIndent(persistedNodeGroups{Version: 2, Groups: sortedNodeGroups(groups), Assignments: assignments, Orders: orders, GroupOrder: groupOrder}, "", "  ")
	if err != nil {
		return err
	}
	if err := writeNodeGroupsAtomic(h.groupStatePath, data); err != nil {
		return fmt.Errorf("保存节点分组失败: %w", err)
	}
	h.groups, h.nodeGroups, h.nodeOrders, h.groupOrder = groups, assignments, orders, groupOrder
	return nil
}

func writableNodeGroupTarget(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("节点分组状态路径不是普通文件，拒绝覆盖")
	}
	return nil
}

func writeNodeGroupsAtomic(path string, data []byte) error {
	if err := writableNodeGroupTarget(path); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".node-groups-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		if err := writableNodeGroupTarget(path); err != nil {
			return err
		}
		// Go 1.20 uses MoveFileEx(REPLACE_EXISTING) on Windows; never remove the
		// previous state first. A reader's short-lived Windows handle can delay it.
		err = os.Rename(file.Name(), path)
		if err == nil || runtime.GOOS != "windows" || attempt >= 9 {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// NodeGroupOf gives the group a machine is in: its id and name, both "" for
// the root. It fails while the group file cannot be read, since every
// machine would then look ungrouped.
func (h *Hub) NodeGroupOf(nodeID string) (id, name string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.groupLoadErr != nil {
		return "", "", fmt.Errorf("节点分组状态读取失败，请修复 %s 后重启控制端: %w", h.groupStatePath, h.groupLoadErr)
	}
	id = h.nodeGroups[nodeID]
	return id, h.groups[id], nil
}

// NodeGroups lists only custom groups. group_id="" is the implicit root.
func (h *Hub) NodeGroups() ([]NodeGroup, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.groupLoadErr != nil {
		return nil, fmt.Errorf("节点分组状态读取失败，请修复 %s 后重启控制端: %w", h.groupStatePath, h.groupLoadErr)
	}
	groups := sortedNodeGroups(h.groups)
	ranks := make(map[string]int, len(h.groupOrder))
	for rank, id := range h.groupOrder {
		ranks[id] = rank
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, hasA := ranks[groups[i].ID]
		b, hasB := ranks[groups[j].ID]
		if hasA != hasB {
			return hasA
		}
		return hasA && a < b
	})
	return groups, nil
}

func (h *Hub) CreateNodeGroup(name string) (NodeGroup, error) {
	name, err := validNodeGroupName(name)
	if err != nil {
		return NodeGroup{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, existing := range h.groups {
		if existing == name {
			return NodeGroup{}, fmt.Errorf("分组名称 %q 已存在", name)
		}
	}
	var group NodeGroup
	for {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return NodeGroup{}, err
		}
		group = NodeGroup{ID: hex.EncodeToString(random[:]), Name: name}
		if _, exists := h.groups[group.ID]; !exists {
			break
		}
	}
	groups := copyNodeGroupMap(h.groups)
	groups[group.ID] = name
	groupOrder := append([]string{}, h.groupOrder...)
	if len(groupOrder) > 0 {
		groupOrder = append(groupOrder, group.ID)
	}
	if err := h.commitNodeGroupsLocked(groups, copyNodeGroupMap(h.nodeGroups), copyNodeOrders(h.nodeOrders), groupOrder); err != nil {
		return NodeGroup{}, err
	}
	return group, nil
}

func (h *Hub) RenameNodeGroup(id, name string) error {
	if id == "" {
		return fmt.Errorf("未分组根目录不能改名")
	}
	name, err := validNodeGroupName(name)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.groups[id]; !exists {
		return fmt.Errorf("分组不存在")
	}
	for otherID, otherName := range h.groups {
		if otherID != id && otherName == name {
			return fmt.Errorf("分组名称 %q 已存在", name)
		}
	}
	groups := copyNodeGroupMap(h.groups)
	groups[id] = name
	return h.commitNodeGroupsLocked(groups, copyNodeGroupMap(h.nodeGroups), copyNodeOrders(h.nodeOrders))
}

func (h *Hub) DeleteNodeGroup(id string) error {
	if id == "" {
		return fmt.Errorf("未分组根目录不能删除")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.groups[id]; !exists {
		return fmt.Errorf("分组不存在")
	}
	groups, assignments := copyNodeGroupMap(h.groups), copyNodeGroupMap(h.nodeGroups)
	orders := copyNodeOrders(h.nodeOrders)
	if _, manualRoot := orders[""]; manualRoot {
		orders[""] = append(h.completeNodeOrderLocked("", orders[""]), h.completeNodeOrderLocked(id, orders[id])...)
	}
	delete(orders, id)
	delete(groups, id)
	for nodeID, groupID := range assignments {
		if groupID == id {
			delete(assignments, nodeID)
		}
	}
	return h.commitNodeGroupsLocked(groups, assignments, orders, removeNodeOrderID(h.groupOrder, id))
}

func (h *Hub) SetNodeGroup(nodeID, groupID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.nodes[nodeID]; !exists {
		return fmt.Errorf("节点 %q 不存在", nodeID)
	}
	if groupID != "" {
		if _, exists := h.groups[groupID]; !exists {
			return fmt.Errorf("分组不存在")
		}
	}
	assignments := copyNodeGroupMap(h.nodeGroups)
	orders := copyNodeOrders(h.nodeOrders)
	if oldGroup := h.nodeGroups[nodeID]; oldGroup != groupID {
		if oldOrder, manual := orders[oldGroup]; manual {
			orders[oldGroup] = removeNodeOrderID(oldOrder, nodeID)
		}
		if targetOrder, manual := orders[groupID]; manual {
			orders[groupID] = append(h.completeNodeOrderLocked(groupID, targetOrder), nodeID)
		}
	}
	if groupID == "" {
		delete(assignments, nodeID)
	} else {
		assignments[nodeID] = groupID
	}
	return h.commitNodeGroupsLocked(copyNodeGroupMap(h.groups), assignments, orders)
}
