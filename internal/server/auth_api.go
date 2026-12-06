package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (a *apiServer) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/login" || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	if _, ok := a.sessions.lookup(r, a.accounts); ok {
		http.Redirect(w, r, a.externalPath("/"), http.StatusSeeOther)
		return
	}
	data, err := loginFS.ReadFile("web/login.html")
	if err != nil {
		http.Error(w, "login page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (a *apiServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	if !requestOriginAllowed(r, a.cfg.AllowedOrigins) {
		writeErr(w, http.StatusForbidden, crossSiteError(r))
		return
	}
	ip := clientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), a.cfg.TrustedProxies)
	limiter := a.getAuthLimiter()
	if wait := limiter.retryAfter(ip, time.Now()); wait > 0 {
		w.Header().Set("Retry-After", retrySeconds(wait))
		writeErr(w, http.StatusTooManyRequests, fmt.Errorf("登录尝试过多，请稍后重试"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var in struct{ Username, Password string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("登录信息格式无效"))
		return
	}
	p := principal{}
	if a.accounts != nil {
		if u, ok := a.accounts.authenticate(in.Username, in.Password); ok {
			p = principal{Username: u.Username, Role: a.accounts.baseRole(u.Role), RoleID: u.Role, Hash: u.Hash}
		}
	} else {
		if in.Username == "admin" && in.Password != "" && in.Password == a.cfg.UIPassword {
			p = principal{Username: "admin", Role: "admin"}
		}
		if in.Username == "viewer" && in.Password != "" && in.Password == a.cfg.ViewerPassword {
			p = principal{Username: "viewer", Role: "viewer"}
		}
	}
	if p.Role == "" {
		limiter.failure(ip, time.Now())
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("用户名或密码错误"))
		return
	}
	limiter.success(ip)
	if err := a.sessions.issue(w, p, secureBrowserCookie(r, a.cfg.TrustedProxies)); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"role": p.Role, "username": p.Username})
}

func (a *apiServer) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	a.sessions.revoke(r)
	clearSessionCookie(w, secureBrowserCookie(r, a.cfg.TrustedProxies))
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}

func (a *apiServer) handleUsers(w http.ResponseWriter, r *http.Request) {
	if a.accounts == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("账号管理尚未初始化"))
		return
	}
	role := a.roleOf(r)
	if !canManageAccounts(role) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可管理账号"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		users := a.accounts.list()
		if role != "admin" {
			p := a.principalOf(r)
			for i := range users {
				ids := make([]string, 0, len(users[i].NodeIDs))
				for _, id := range users[i].NodeIDs {
					if a.canViewNode(p, id) {
						ids = append(ids, id)
					}
				}
				users[i].NodeIDs = ids
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": users})
	case http.MethodPost:
		var in struct{ Username, Role, Password string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if role == "manager" && in.Role == "admin" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("只有超级管理员可创建超级管理员账号"))
			return
		}
		if err := a.accounts.create(in.Username, in.Role, in.Password, role); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"result": "created"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("方法不支持"))
	}
}

func (a *apiServer) handleUser(w http.ResponseWriter, r *http.Request) {
	if a.accounts == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("账号管理尚未初始化"))
		return
	}
	p := a.principalOf(r)
	if r.URL.Path == "/api/users/password" {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
			return
		}
		var in struct {
			OldPassword string `json:"old_password"`
			NewPassword string `json:"new_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if _, ok := a.accounts.authenticate(p.Username, in.OldPassword); !ok {
			writeErr(w, http.StatusForbidden, fmt.Errorf("原密码错误"))
			return
		}
		if err := a.accounts.setPassword(p.Username, in.NewPassword); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		a.sessions.revokeUser(p.Username)
		clearSessionCookie(w, secureBrowserCookie(r, a.cfg.TrustedProxies))
		writeJSON(w, http.StatusOK, map[string]string{"result": "changed"})
		return
	}
	actorRole := a.roleOf(r)
	if !canManageAccounts(actorRole) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可管理账号"))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/users/")
	parts := strings.Split(rest, "/")
	if p.Role != "admin" && len(parts) > 0 {
		if targetRole, found := a.accounts.roleOf(parts[0]); found && targetRole == "admin" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("管理员不能管理超级管理员账号"))
			return
		}
	}
	if len(parts) == 2 && parts[1] == "nodes" && r.Method == http.MethodPut {
		if p.Role != "admin" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员可分配机器查看权限"))
			return
		}
		var in struct {
			AllNodes bool     `json:"all_nodes"`
			NodeIDs  []string `json:"node_ids"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("机器权限参数无效: %w", err))
			return
		}
		known := make(map[string]bool)
		for _, node := range a.hub.Nodes() {
			known[node.ID] = true
		}
		for _, id := range a.children.nodeIDs() {
			known[id] = true
		}
		for _, id := range a.accounts.nodeIDs(parts[0]) {
			known[id] = true
		}
		for _, id := range in.NodeIDs {
			if !known[id] {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("机器 %q 不存在", id))
				return
			}
		}
		if err := a.accounts.setNodeAccess(parts[0], in.AllNodes, in.NodeIDs); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
		return
	}
	if len(parts) == 2 && parts[1] == "role" && r.Method == http.MethodPost {
		var in struct {
			Role string `json:"role"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if p.Role != "admin" && in.Role == "admin" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("只有超级管理员可授予超级管理员角色"))
			return
		}
		if err := a.accounts.setRole(parts[0], in.Role, actorRole); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		a.sessions.revokeUser(parts[0])
		if parts[0] == p.Username {
			clearSessionCookie(w, secureBrowserCookie(r, a.cfg.TrustedProxies))
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "changed", "role": in.Role})
		return
	}
	if len(parts) == 2 && parts[1] == "reset" && r.Method == http.MethodPost {
		var in struct {
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := a.accounts.setPassword(parts[0], in.Password, actorRole); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		a.sessions.revokeUser(parts[0])
		if parts[0] == p.Username {
			clearSessionCookie(w, secureBrowserCookie(r, a.cfg.TrustedProxies))
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "changed"})
		return
	}
	if len(parts) == 1 && parts[0] != "" && r.Method == http.MethodDelete {
		if parts[0] == p.Username {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("不能删除当前登录账号"))
			return
		}
		if err := a.accounts.delete(parts[0], actorRole); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		a.sessions.revokeUser(parts[0])
		a.revokeOrphanMCPTokens()
		writeJSON(w, http.StatusOK, map[string]string{"result": "deleted"})
		return
	}
	writeErr(w, http.StatusNotFound, fmt.Errorf("账号操作不存在"))
}
