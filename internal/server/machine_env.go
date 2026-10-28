package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"jarpilot/internal/agent"
	"jarpilot/internal/proto"
)

func (a *apiServer) handleMachineEnv(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !canOperate(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权管理机器环境变量"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	supported := entry != nil && entry.conn != nil && entry.info.MachineEnv
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 尚不支持机器环境变量，请先升级"))
		return
	}
	var action string
	var payload any
	switch r.Method {
	case http.MethodGet:
		action = proto.ActionMachineEnvGet
	case http.MethodPut:
		mutating := agent.MachineEnvPayload{}
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &mutating) != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("机器环境变量请求格式无效"))
			return
		}
		action, payload = proto.ActionMachineEnvSet, mutating
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := a.hub.Call(nodeID, action, "", payload)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
