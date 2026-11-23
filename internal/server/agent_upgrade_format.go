package server

import "strings"

func agentUpgradeFormat(filename string) string {
	name := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case strings.HasSuffix(name, ".zip"):
		return "zip"
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		return "tgz"
	case strings.HasSuffix(name, ".gz"):
		return "gzip"
	default:
		return ""
	}
}

func (a *apiServer) supportsCompressedAgentUpgrade(nodeID string) bool {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	entry := a.hub.nodes[nodeID]
	return entry != nil && entry.conn != nil && entry.info.AgentCompressedUpgrade
}
