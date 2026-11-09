package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

func (a *apiServer) handleRoles(w http.ResponseWriter, r *http.Request) {
	if a.accounts == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("账号管理尚未初始化"))
		return
	}
	p := a.principalOf(r)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/roles" {
		if !canManageAccounts(a.roleOf(r)) || !a.accounts.menuAllowed(roleID, "accounts") {
			writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权查看角色"))
			return
		}
		roles := a.accounts.listRoles()
		visible := make([]roleDefinition, 0, len(roles))
		for _, role := range roles {
			if role.ID != "admin" && role.ID != "manager" && role.ID != "viewer" {
				visible = append(visible, role)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"roles": visible, "menus": roleMenuCatalog, "actions": roleActionCatalog})
		return
	}
	if roleID != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员可维护角色"))
		return
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut:
		var role roleDefinition
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&role); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("角色参数无效: %w", err))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path != "/api/roles" || r.Method == http.MethodPut && r.URL.Path != "/api/roles/"+role.ID {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("角色地址与标识不一致"))
			return
		}
		_, exists := a.accounts.rolePermissions(role.ID)
		if r.Method == http.MethodPost && exists || r.Method == http.MethodPut && !exists {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("角色已存在或不存在"))
			return
		}
		if err := a.accounts.saveRole(role); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		for _, user := range a.accounts.list() {
			if user.Role == role.ID {
				a.sessions.revokeUser(user.Username)
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "saved"})
	case http.MethodDelete:
		id := strings.TrimPrefix(r.URL.Path, "/api/roles/")
		if id == "" || strings.Contains(id, "/") {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("角色标识无效"))
			return
		}
		if err := a.accounts.deleteRole(id); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "deleted"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("方法不支持"))
	}
}
