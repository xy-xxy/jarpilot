package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"jarpilot/internal/version"
)

// The "MCP 接入" card on the home page: only the super administrator turns
// MCP on and issues or revokes tokens, for any account.

func (a *apiServer) handleMCPSettings(w http.ResponseWriter, r *http.Request) {
	if a.roleOf(r) != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员可管理 MCP 接入"))
		return
	}
	if a.mcp == nil || a.accounts == nil {
		writeErr(w, http.StatusServiceUnavailable, errMCPDisabled)
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/mcp"), "/")
	switch {
	case rest == "" && r.Method == http.MethodGet:
		a.writeMCPSettings(w, r)
	case rest == "" && r.Method == http.MethodPut:
		// A field left out keeps its value.
		var patch struct {
			Enabled *bool `json:"enabled"`
			LANOnly *bool `json:"lan_only"`
		}
		if err := decodeStrict(r, &patch); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		in, err := a.mcp.settings()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if patch.Enabled != nil {
			in.Enabled = *patch.Enabled
		}
		if patch.LANOnly != nil {
			in.LANOnly = *patch.LANOnly
		}
		if err := a.mcp.setSettings(in); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		log.Printf("MCP 接入设置已修改：开启=%v 仅局域网=%v（%s）", in.Enabled, in.LANOnly, a.principalOf(r).Username)
		a.writeMCPSettings(w, r)
	case rest == "guide" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]string{"markdown": mcpGuide, "version": version.Version, "path": a.externalPath("/mcp")})
	case rest == "tokens" && r.Method == http.MethodPost:
		var in struct {
			Name        string `json:"name"`
			Username    string `json:"username"`
			ReadOnly    bool   `json:"read_only"`
			ExpiresDays int    `json:"expires_days"`
		}
		if err := decodeStrict(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if _, ok := a.accounts.record(in.Username); !ok {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("账号 %s 不存在", in.Username))
			return
		}
		if in.ExpiresDays < 0 || in.ExpiresDays > 3650 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("有效天数应在 0 到 3650 之间，0 表示不过期"))
			return
		}
		token, item, err := a.mcp.create(in.Name, in.Username, a.principalOf(r).Username, in.ReadOnly, time.Duration(in.ExpiresDays)*24*time.Hour)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"token": token, "item": item})
	case strings.HasPrefix(rest, "tokens/") && r.Method == http.MethodDelete:
		item, err := a.mcp.delete(strings.TrimPrefix(rest, "tokens/"))
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		log.Printf("MCP 令牌已撤销：%s（账号 %s，%s 撤销）", item.Name, item.Username, a.principalOf(r).Username)
		writeJSON(w, http.StatusOK, map[string]string{"result": "deleted"})
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("MCP 设置操作不存在"))
	}
}

func (a *apiServer) writeMCPSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := a.mcp.settings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	tokens, err := a.mcp.list()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	accounts := []map[string]string{}
	for _, account := range a.accounts.list() {
		accounts = append(accounts, map[string]string{"username": account.Username, "role": account.Role})
	}
	// How this browser's address looks to the LAN limit, so the page can warn
	// before the limit shuts the administrator's own assistant out.
	client := mcpClientAddress(r, a.cfg.TrustedProxies)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": settings.Enabled, "lan_only": settings.LANOnly, "tokens": tokens,
		"accounts": accounts, "path": a.externalPath("/mcp"), "client_ip": client, "client_lan": lanAddress(client)})
}

// revokeOrphanMCPTokens drops the tokens of deleted accounts.
func (a *apiServer) revokeOrphanMCPTokens() {
	if a.mcp == nil || a.accounts == nil {
		return
	}
	if err := a.mcp.revokeMissing(func(username string) bool { _, ok := a.accounts.record(username); return ok }); err != nil {
		log.Printf("撤销已删除账号的 MCP 令牌失败: %v", err)
	}
}

func decodeStrict(r *http.Request, out any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("请求内容无效: %v", err)
	}
	return nil
}
