package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"jarpilot/internal/proto"
)

func (a *apiServer) handleExistingService(w http.ResponseWriter, r *http.Request, parts []string) {
	if a.roleOf(r) != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可添加已有服务"))
		return
	}
	action := proto.ActionAddExisting
	if len(parts) == 3 && parts[2] == "inspect" {
		action = proto.ActionInspectExisting
	} else if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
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
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	data, err := a.hub.Call(parts[0], action, "", json.RawMessage(body))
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
