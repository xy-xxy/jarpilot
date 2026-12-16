package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const resourceTuneForbidden = "仅超级管理员可调整资源占用"

// resourceTuneRoute relays a resource usage target to the Agent. Reading is as
// restricted as writing: no other role learns that a machine has one.
func resourceTuneRoute(action string) nodeHandler {
	return func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
		if a.principalOf(r).Role != "admin" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("%s", resourceTuneForbidden))
			return
		}
		a.hub.mu.Lock()
		entry := a.hub.nodes[nodeID]
		supported := entry != nil && entry.conn != nil && entry.info.ResourceTune
		a.hub.mu.Unlock()
		if !supported {
			writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 离线或版本较旧，请先升级 Agent"))
			return
		}
		var payload json.RawMessage
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
			var setting proto.ResourceTunePayload
			if err != nil || json.Unmarshal(body, &setting) != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("资源占用参数无效"))
				return
			}
			if setting, err = proto.NormalizeResourceTune(setting); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			payload, _ = json.Marshal(setting)
		}
		data, err := a.hub.CallT(nodeID, action, "", payload, 30*time.Second)
		a.writeAgentReply(w, nodeID, data, err, false)
	}
}

// isResourceTunePath matches the paths handleNode dispatches to
// resourceTuneRoute, for local machines and for those of child controllers.
func isResourceTunePath(path string) bool {
	if !strings.HasPrefix(path, "/api/nodes/") {
		return false
	}
	parts := nodeRouteParts(path)
	return len(parts) >= 2 && parts[1] == "resource-tune"
}
