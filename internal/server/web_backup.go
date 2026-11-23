package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"jarpilot/internal/proto"
)

func (a *apiServer) nodeHasWebBackups(nodeID string) bool {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	node := a.hub.nodes[nodeID]
	return node != nil && node.info.WebBackups
}

func (a *apiServer) nodeHasWebDirectorySync(nodeID string) bool {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	node := a.hub.nodes[nodeID]
	return node != nil && node.info.WebDirectorySync
}

func validWebBackupScope(scope string) bool {
	if scope == "web" {
		return true
	}
	if !strings.HasPrefix(scope, "web:") {
		return false
	}
	index := strings.TrimPrefix(scope, "web:")
	if index == "" || strings.IndexFunc(index, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return false
	}
	_, err := strconv.Atoi(index)
	return err == nil
}

func (a *apiServer) handleWebBackup(w http.ResponseWriter, r *http.Request, nodeID, serviceName, operation string) {
	method, action := http.MethodGet, proto.ActionWebBackups
	if operation == "backup" {
		method, action = http.MethodPost, proto.ActionWebBackup
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	if method == http.MethodPost && !canManageFilesAndBackups(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权创建前端备份"))
		return
	}
	if !a.nodeHasWebBackups(nodeID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标节点 Agent，当前节点不支持前端自动压缩备份"))
		return
	}
	payload := proto.FilePathPayload{Scope: r.URL.Query().Get("scope")}
	if method == http.MethodPost {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("备份参数无效: %w", err))
			return
		}
	}
	if payload.Path != "" || !validWebBackupScope(payload.Scope) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请指定有效的前端目录 scope（web 或 web:N）"))
		return
	}
	if method == http.MethodPost {
		note, err := proto.NormalizeBackupNote(payload.Note)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		payload.Note = note
		if note != "" && !a.nodeHasBackupNotes(nodeID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标 Agent，再使用备份备注"))
			return
		}
	}
	data, err := a.hub.CallT(nodeID, action, serviceName, payload, updateJarTimeout)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
