package server

import (
	"fmt"
	"time"
)

// orderAgentUpgradeTargets follows the connections actually in use. A target
// reached through a selected jump Agent must finish before that jump upgrades.
func (a *apiServer) orderAgentUpgradeTargets(targets []string) ([]string, map[string]string, error) {
	selected := make(map[string]bool, len(targets))
	unique := make([]string, 0, len(targets))
	for _, id := range targets {
		if id == "" || selected[id] {
			continue
		}
		selected[id] = true
		unique = append(unique, id)
	}
	via := make(map[string]string, len(unique))
	a.hub.mu.Lock()
	for _, id := range unique {
		entry := a.hub.nodes[id]
		if entry == nil || entry.conn == nil {
			continue
		}
		ep, _ := splitLegacyEndpoint(entry.conn.dialEndpoint)
		ep, _ = splitTLSEndpoint(ep)
		if relay, ok := parseRelayEndpoint(ep); ok && selected[relay.via] {
			via[id] = relay.via
		}
	}
	a.hub.mu.Unlock()
	order := make([]string, 0, len(unique))
	state := make(map[string]int, len(unique))
	var visit func(string) error
	visit = func(id string) error {
		if state[id] == 2 {
			return nil
		}
		if state[id] == 1 {
			return fmt.Errorf("跳板依赖形成循环，无法安全排序")
		}
		state[id] = 1
		for _, child := range unique {
			if via[child] == id {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		state[id] = 2
		order = append(order, id)
		return nil
	}
	for _, id := range unique {
		if err := visit(id); err != nil {
			return nil, nil, err
		}
	}
	return order, via, nil
}

func (a *apiServer) agentUpgradeConnection(id string) *agentConn {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	if e := a.hub.nodes[id]; e != nil {
		return e.conn
	}
	return nil
}

func (a *apiServer) waitAgentUpgradeReconnect(id string, previous *agentConn, version string, cancelled func() bool) error {
	deadline := time.Now().Add(180 * time.Second)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cancelled() {
			return errOperationCancelled
		}
		a.hub.mu.Lock()
		e := a.hub.nodes[id]
		ready := e != nil && e.conn != nil && e.conn != previous && (version == "" || e.info.Version == version)
		a.hub.mu.Unlock()
		if ready {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("下级 Agent 未在 180 秒内以新版本重新上线；为保护连接，跳过其跳板升级")
		}
		<-ticker.C
	}
}
