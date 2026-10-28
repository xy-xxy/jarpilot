package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"jarpilot/internal/proto"
)

func (a *apiServer) handleSystemTime(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !canRebootMachine(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可同步机器时间和时区"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	supported := entry != nil && entry.conn != nil && entry.info.SystemTime
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 尚不支持系统时间同步，请先升级并连接"))
		return
	}
	var action string
	var payload any
	switch r.Method {
	case http.MethodGet:
		action = proto.ActionSystemTimeGet
	case http.MethodPost:
		var p proto.SystemTimePayload
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&p); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("时间同步请求格式无效: %w", err))
			return
		}
		action, payload = proto.ActionSystemTimeSet, p
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := a.hub.CallT(nodeID, action, "", payload, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
