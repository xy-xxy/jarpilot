package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"jarpilot/internal/proto"
)

func (a *apiServer) nodeHasBackupNotes(nodeID string) bool {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	node := a.hub.nodes[nodeID]
	return node != nil && node.conn != nil && node.info.BackupNotes
}

func (a *apiServer) handleBackupNote(w http.ResponseWriter, r *http.Request, nodeID, serviceName string, web bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("修改备份备注需要 POST 请求"))
		return
	}
	if !canManageFilesAndBackups(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权修改备份备注"))
		return
	}
	if !a.nodeHasBackupNotes(nodeID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标 Agent，再使用备份备注"))
		return
	}
	var p proto.BackupNotePayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	valid := p.Scope == "" && jarBackupDeleteName.MatchString(p.File)
	if web {
		valid = validWebBackupScope(p.Scope) && webBackupDeleteName.MatchString(p.File) && p.ExpectedPath != ""
	}
	if !valid {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请从当前备份列表选择有效记录"))
		return
	}
	note, err := proto.NormalizeBackupNote(p.Note)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p.Note = note
	data, err := a.hub.CallT(nodeID, proto.ActionSetBackupNote, serviceName, p, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
