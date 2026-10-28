package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"jarpilot/internal/proto"
)

func (a *apiServer) handleWebRollback(w http.ResponseWriter, r *http.Request, nodeID, serviceName string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("前端回滚需要 POST 请求"))
		return
	}
	if !canManageFilesAndBackups(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权回滚前端目录"))
		return
	}
	a.hub.mu.Lock()
	node := a.hub.nodes[nodeID]
	supported := node != nil && node.conn != nil && node.info.WebRollback
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 离线或版本过旧，请升级后使用前端回滚"))
		return
	}
	var payload proto.WebRollbackPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("回滚参数无效: %w", err))
		return
	}
	if !validWebBackupScope(payload.Scope) || !webBackupDeleteName.MatchString(payload.File) || payload.ExpectedPath == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请从当前前端备份列表选择有效备份"))
		return
	}
	if payload.Note != "" {
		if !a.nodeHasBackupNotes(nodeID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标 Agent，再使用备份备注"))
			return
		}
		note, noteErr := proto.NormalizeBackupNote(payload.Note)
		if noteErr != nil {
			writeErr(w, http.StatusBadRequest, noteErr)
			return
		}
		payload.Note = note
	}
	data, err := a.hub.CallT(nodeID, proto.ActionWebRollback, serviceName, payload, 15*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
