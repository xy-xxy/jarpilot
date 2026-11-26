package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// seesAllChildren reports whether p may see the child controllers' names,
// addresses and accounts: a managing role that sees every machine.
func (a *apiServer) seesAllChildren(p principal) bool {
	if p.Role == "admin" {
		return true
	}
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	role := p.Role
	if a.accounts != nil {
		role = a.accounts.effectiveRole(roleID, p.Role, http.MethodGet, "/api/children")
	}
	return canManage(role) && (a.accounts == nil || a.accounts.allNodes(p.Username))
}

// GET  /api/children                      list child controllers
// POST /api/children                      add or update (id set) one
// POST /api/children/{remove|reconnect|retrust}  {"id": "..."}
// /api/children/upgrade*                  see handleChildUpgrade
//
// Reading needs a managing role; changes are reserved for super admins by
// the route table, because the stored child account acts on every machine
// of the child controller.
func (a *apiServer) handleChildren(w http.ResponseWriter, r *http.Request) {
	if a.children == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("下级控制端功能不可用"))
		return
	}
	if !a.seesAllChildren(a.principalOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅可查看全部机器的超级管理员或管理员可查看下级控制端"))
		return
	}
	action := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/children"), "/")
	switch action {
	case "upgrade", "upgrade-info", "upgrade-status":
		a.handleChildUpgrade(w, r, action)
		return
	}
	if r.Method == http.MethodGet && action == "" {
		writeJSON(w, http.StatusOK, map[string]any{"children": a.children.views(), "server_id": a.children.id()})
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET/POST"))
		return
	}
	if a.principalOf(r).Role != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员可管理下级控制端"))
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	switch action {
	case "":
		var input childServerInput
		if err := decoder.Decode(&input); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("参数无效: %w", err))
			return
		}
		view, err := a.children.upsert(r.Context(), input)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case "remove", "reconnect", "retrust":
		var input struct {
			ID string `json:"id"`
		}
		if err := decoder.Decode(&input); err != nil || !childIDRe.MatchString(input.ID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请指定下级控制端"))
			return
		}
		var err error
		switch action {
		case "remove":
			err = a.children.remove(input.ID)
		case "reconnect":
			err = a.children.reconnect(input.ID)
		default:
			_, err = a.children.retrust(r.Context(), input.ID)
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径"))
	}
}
