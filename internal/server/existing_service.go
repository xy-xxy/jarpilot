package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"jarpilot/internal/proto"
)

func (a *apiServer) handleExistingService(w http.ResponseWriter, r *http.Request, parts []string) {
	if !canAddService(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权添加服务"))
		return
	}
	action := proto.ActionAddExisting
	if len(parts) == 3 && parts[2] == "processes" {
		action = proto.ActionListJavaProcesses
	} else if len(parts) == 3 && parts[2] == "inspect" {
		action = proto.ActionInspectExisting
	} else if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	if action == proto.ActionListJavaProcesses && r.Method != http.MethodGet || action != proto.ActionListJavaProcesses && r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	a.hub.mu.Lock()
	node := a.hub.nodes[parts[0]]
	supported := node != nil && node.info.ExistingServices
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("该节点需先升级到支持已有服务接管的 Agent（0.21.0 或更新版本）"))
		return
	}
	var body json.RawMessage
	if action != proto.ActionListJavaProcesses {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		body = data
		if action == proto.ActionAddExisting {
			if err := a.requireServiceCapabilities(parts[0], body, true); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		}
	}
	data, err := a.hub.Call(parts[0], action, "", body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if action == proto.ActionAddExisting {
		a.hub.RefreshServices(parts[0])
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
