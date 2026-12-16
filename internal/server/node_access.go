package server

import "strings"

// A scoped account only sees dial addresses of its currently visible nodes.
// An unattached address is never listed for a scoped account.
func (a *apiServer) visibleDialEndpoints(p principal) map[string]bool {
	if a.accounts == nil || p.Role == "admin" || a.accounts.allNodes(p.Username) {
		return nil
	}
	allowed := make(map[string]bool)
	a.hub.mu.Lock()
	for id, entry := range a.hub.nodes {
		if entry.conn != nil && entry.conn.dialEndpoint != "" && a.canViewNode(p, id) {
			allowed[entry.conn.dialEndpoint] = true
		}
	}
	a.hub.mu.Unlock()
	return allowed
}

func (a *apiServer) canUseDialEndpoint(p principal, endpoint string, allowNew bool) bool {
	allowed := a.visibleDialEndpoints(p)
	if allowed == nil {
		return true
	}
	ep := normalizeDialEndpoint(strings.TrimSpace(endpoint))
	if allowed[ep] {
		return true
	}
	if !allowNew {
		return false
	}
	for _, existing := range a.dialer.List() {
		if existing == ep {
			return false
		}
	}
	return true
}

func (a *apiServer) canViewOperationPath(p principal, path string) bool {
	if p.Role != "admin" && isResourceTunePath(path) {
		return false
	}
	if a.accounts == nil || p.Role == "admin" || a.accounts.allNodes(p.Username) {
		return true
	}
	if !strings.HasPrefix(path, "/api/nodes/") {
		return false
	}
	id := strings.SplitN(strings.TrimPrefix(path, "/api/nodes/"), "/", 2)[0]
	return id != "" && a.canViewNode(p, id)
}
