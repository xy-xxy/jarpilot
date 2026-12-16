package server

import (
	"fmt"
	"sync"

	"jarpilot/internal/proto"
)

// upgradeReservation marks a node whose Agent is being upgraded. Once the
// upgrade is accepted, version and previous identify the new Agent so the
// reservation ends the moment it registers, not on the next poll.
type upgradeReservation struct {
	version  string
	previous *agentConn
}

// The gate reserves one node for an Agent upgrade before its file transfer
// starts. Mutations already in flight finish first; later mutations are denied.
// Hub.mu protects both maps and the node connection snapshot.
func (h *Hub) reserveNodeUpgrade(nodeID string) (func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.nodes[nodeID] == nil || h.nodes[nodeID].conn == nil {
		return nil, fmt.Errorf("节点 %s 当前离线", nodeID)
	}
	if h.upgradingNodes[nodeID] != nil {
		return nil, fmt.Errorf("节点 %s 的 Agent 已在升级，请等待重新上线", nodeID)
	}
	if h.activeNodeMutations[nodeID] > 0 {
		return nil, fmt.Errorf("节点 %s 仍有操作在执行，请完成后再升级 Agent", nodeID)
	}
	if h.upgradingNodes == nil {
		h.upgradingNodes = make(map[string]*upgradeReservation)
	}
	reservation := &upgradeReservation{}
	h.upgradingNodes[nodeID] = reservation
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			if h.upgradingNodes[nodeID] == reservation {
				delete(h.upgradingNodes, nodeID)
			}
			h.mu.Unlock()
		})
	}, nil
}

// expectUpgradedAgent records which Agent version ends the reservation.
func (h *Hub) expectUpgradedAgent(nodeID, version string, previous *agentConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r := h.upgradingNodes[nodeID]; r != nil {
		r.version, r.previous = version, previous
	}
}

// finishUpgradeOnRegisterLocked ends the reservation when the expected new
// Agent registers on a new connection.
func (h *Hub) finishUpgradeOnRegisterLocked(node proto.NodeInfo, conn *agentConn) {
	if r := h.upgradingNodes[node.ID]; r != nil && r.version != "" && node.Version == r.version && conn != r.previous {
		delete(h.upgradingNodes, node.ID)
	}
}

func (h *Hub) nodeUpgrading(nodeID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.upgradingNodes[nodeID] != nil
}

func (h *Hub) beginNodeMutation(nodeID string) (func(), error) {
	h.mu.Lock()
	if h.upgradingNodes[nodeID] != nil {
		h.mu.Unlock()
		return nil, fmt.Errorf("节点 %s 的 Agent 正在升级，请稍后再操作", nodeID)
	}
	if h.activeNodeMutations == nil {
		h.activeNodeMutations = make(map[string]int)
	}
	h.activeNodeMutations[nodeID]++
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			h.activeNodeMutations[nodeID]--
			if h.activeNodeMutations[nodeID] == 0 {
				delete(h.activeNodeMutations, nodeID)
			}
			h.mu.Unlock()
		})
	}, nil
}

func readOnlyControlAction(action string) bool {
	switch action {
	case proto.ActionPing, proto.ActionList, proto.ActionGet, proto.ActionSysInfo, proto.ActionLogs,
		proto.ActionAgentLog, proto.ActionJdkList, proto.ActionDBList, proto.ActionDBPing,
		proto.ActionMachineRebootStatus, proto.ActionMachineEnvGet, proto.ActionSystemTimeGet, proto.ActionContainerInfo,
		proto.ActionSystemPkgInfo, proto.ActionSystemPkgOutput, proto.ActionResourceTuneGet:
		return true
	}
	return false
}

// Relay traffic carries existing downstream control connections and temporary
// database/web proxies. Its long-poll reads can remain active indefinitely,
// so counting them as a node mutation would prevent a jump Agent from ever
// reserving its own upgrade. Program and configuration changes remain gated.
func trackedNodeMutation(action string) bool {
	if readOnlyControlAction(action) {
		return false
	}
	switch action {
	case proto.ActionRelayOpen, proto.ActionRelayRead, proto.ActionRelayWrite, proto.ActionRelayClose:
		return false
	case proto.ActionTerminalRead, proto.ActionTerminalStop:
		// Likewise a long poll, for as long as somebody watches a command.
		return false
	case proto.ActionSystemPkgInstall:
		// Held explicitly across the whole background package installation.
		return false
	}
	return true
}
