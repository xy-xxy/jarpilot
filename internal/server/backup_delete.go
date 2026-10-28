package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"jarpilot/internal/proto"
)

var jarBackupDeleteName = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}\.jar$`)
var webBackupDeleteName = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}\.[0-9]{9}-[a-f0-9]{16}\.zip$`)

func (a *apiServer) handleDeleteBackup(w http.ResponseWriter, r *http.Request, nodeID, serviceName string, web bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("删除备份需要 POST 请求"))
		return
	}
	if !canManageFilesAndBackups(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权删除备份"))
		return
	}
	a.hub.mu.Lock()
	node := a.hub.nodes[nodeID]
	supported := node != nil && node.info.BackupDelete
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标节点 Agent，当前节点不支持手动删除备份"))
		return
	}
	var payload proto.DeleteBackupPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("删除备份参数无效: %w", err))
		return
	}
	valid := payload.Scope == "" && jarBackupDeleteName.MatchString(payload.File)
	if web {
		valid = validWebBackupScope(payload.Scope) && webBackupDeleteName.MatchString(payload.File)
	}
	if !valid {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请指定该备份列表中的有效文件名和范围"))
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionDeleteBackup, serviceName, payload, 3*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
