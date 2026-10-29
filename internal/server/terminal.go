package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"jarpilot/internal/proto"
)

func (a *apiServer) handleTerminalExec(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	if !canManage(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可执行终端命令"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	supported := entry != nil && entry.conn != nil && entry.info.TerminalExec
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 离线或版本过旧，请先升级并连接"))
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	var p proto.TerminalExecPayload
	if err := decoder.Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("命令参数无效: %w", err))
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("命令请求只能包含一个 JSON 对象"))
		return
	}
	p, err := proto.NormalizeTerminalExec(p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionTerminalExec, "", p, time.Duration(p.TimeoutSeconds+15)*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
