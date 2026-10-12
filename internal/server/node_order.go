package server

import (
	"errors"
	"fmt"
	"log"
	"sort"
)

var errNodeOrderMembersChanged = errors.New("分组成员已变化，请刷新机器列表后重新排序")
var errNodeGroupOrderMembersChanged = errors.New("分组列表已变化，请刷新后重新排序")

func (h *Hub) SetNodeGroupOrder(groupIDs []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(groupIDs) > 0 {
		seen := make(map[string]bool, len(groupIDs))
		for _, id := range groupIDs {
			if id == "" || seen[id] {
				return fmt.Errorf("分组顺序不能包含根目录、空 ID 或重复 ID")
			}
			seen[id] = true
			if _, exists := h.groups[id]; !exists {
				return errNodeGroupOrderMembersChanged
			}
		}
		if len(seen) != len(h.groups) {
			return errNodeGroupOrderMembersChanged
		}
	}
	return h.commitNodeGroupsLocked(copyNodeGroupMap(h.groups), copyNodeGroupMap(h.nodeGroups), copyNodeOrders(h.nodeOrders), groupIDs)
}

func copyNodeOrders(source map[string][]string) map[string][]string {
	copy := make(map[string][]string, len(source))
	for id, order := range source {
		copy[id] = append([]string{}, order...)
	}
	return copy
}

func removeNodeOrderID(order []string, id string) []string {
	result := make([]string, 0, len(order))
	for _, existing := range order {
		if existing != id {
			result = append(result, existing)
		}
	}
	return result
}

// Caller holds h.mu. Keep hidden historical IDs in their saved positions, then
// append currently known members that have not yet been recorded by name and ID.
func (h *Hub) completeNodeOrderLocked(groupID string, order []string) []string {
	result := make([]string, 0, len(order))
	seen := map[string]bool{}
	for _, id := range order {
		if !seen[id] && h.nodeGroups[id] == groupID {
			result = append(result, id)
			seen[id] = true
		}
	}
	var added []string
	for id := range h.nodes {
		if !seen[id] && h.nodeGroups[id] == groupID {
			added = append(added, id)
		}
	}
	sort.Slice(added, func(i, j int) bool {
		a, b := h.nodes[added[i]].info, h.nodes[added[j]].info
		if a.Name == b.Name {
			return added[i] < added[j]
		}
		return a.Name < b.Name
	})
	return append(result, added...)
}

func (h *Hub) appendRegisteredNodeOrderLocked(nodeID string) {
	groupID := h.nodeGroups[nodeID]
	order, manual := h.nodeOrders[groupID]
	if !manual {
		return
	}
	for _, id := range order {
		if id == nodeID {
			return
		}
	}
	orders := copyNodeOrders(h.nodeOrders)
	orders[groupID] = append(removeNodeOrderID(h.completeNodeOrderLocked(groupID, order), nodeID), nodeID)
	if err := h.commitNodeGroupsLocked(copyNodeGroupMap(h.groups), copyNodeGroupMap(h.nodeGroups), orders); err != nil {
		// Registration stays available. The unrecorded node is still rendered at
		// the group's tail, but no failed save is published as persisted order.
		log.Printf("保存新节点 %s 的显示顺序失败: %v", nodeID, err)
	}
}

// SetNodeOrder accepts the complete currently visible membership of one group.
// An explicit empty list resets only that group's order to the default name sort.
func (h *Hub) SetNodeOrder(groupID string, nodeIDs []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.groups[groupID]; groupID != "" && !exists {
		return fmt.Errorf("分组不存在")
	}
	orders := copyNodeOrders(h.nodeOrders)
	if len(nodeIDs) == 0 {
		delete(orders, groupID)
		return h.commitNodeGroupsLocked(copyNodeGroupMap(h.groups), copyNodeGroupMap(h.nodeGroups), orders)
	}
	seen := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		if id == "" || seen[id] {
			return fmt.Errorf("机器顺序不能包含空 ID 或重复 ID")
		}
		seen[id] = true
		if _, exists := h.nodes[id]; !exists || h.nodeGroups[id] != groupID {
			return errNodeOrderMembersChanged
		}
	}
	for id := range h.nodes {
		if h.nodeGroups[id] == groupID && !seen[id] {
			return errNodeOrderMembersChanged
		}
	}
	// Only replace visible slots: removing an offline node from the sidebar does
	// not erase its historical slot if it later reconnects with the same ID.
	next := make([]string, 0, len(nodeIDs)+len(orders[groupID]))
	index := 0
	for _, id := range orders[groupID] {
		if h.nodeGroups[id] != groupID {
			continue
		}
		if _, visible := h.nodes[id]; !visible {
			next = append(next, id)
		} else if index < len(nodeIDs) {
			next = append(next, nodeIDs[index])
			index++
		}
	}
	next = append(next, nodeIDs[index:]...)
	orders[groupID] = next
	return h.commitNodeGroupsLocked(copyNodeGroupMap(h.groups), copyNodeGroupMap(h.nodeGroups), orders)
}

// out starts globally sorted by Name+ID. Reorder only each group's own slots;
// comparing ranks within groups and names across groups is not a total order.
func (h *Hub) applyNodeOrderLocked(out []NodeView) {
	for groupID, order := range h.nodeOrders {
		ranks := make(map[string]int, len(order))
		for rank, id := range order {
			ranks[id] = rank
		}
		var positions []int
		var members []NodeView
		for i, node := range out {
			if node.GroupID == groupID {
				positions = append(positions, i)
				members = append(members, node)
			}
		}
		sort.SliceStable(members, func(i, j int) bool {
			a, hasA := ranks[members[i].ID]
			b, hasB := ranks[members[j].ID]
			if hasA != hasB {
				return hasA
			}
			return hasA && a < b
		})
		for i, position := range positions {
			out[position] = members[i]
		}
	}
}
