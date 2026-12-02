package server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type machineWebRequest struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	Path string `json:"path,omitempty"`
}

func (a *apiServer) machineWebAllowedPrincipal(p principal) bool {
	if a.accounts == nil {
		return canManage(p.Role)
	}
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	return a.accounts.actionAllowed(roleID, http.MethodPost, "/api/nodes/n/web-proxy")
}

func (a *apiServer) handleMachineWebProxy(w http.ResponseWriter, r *http.Request, nodeID string, closePortal bool) {
	if !a.machineWebAllowedPrincipal(a.principalOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权代理机器网页"))
		return
	}
	if r.Method == http.MethodGet && !closePortal {
		writeJSON(w, http.StatusOK, map[string]any{"proxies": a.consoles.machineWebPortals(nodeID)})
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET/POST"))
		return
	}
	var input machineWebRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("网页代理参数无效: %w", err))
		return
	}
	if input.Port < 1 || input.Port > 65535 || net.ParseIP(input.Host) == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请填写 Agent 本机 IP 和有效端口"))
		return
	}
	service := "@web:" + net.JoinHostPort(input.Host, strconv.Itoa(input.Port))
	if closePortal {
		if !a.consoles.closePortal(nodeID + "\x00" + service) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("网页代理未开启"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"closed": true})
		return
	}
	webPath := input.Path
	if webPath == "" {
		webPath = "/"
	}
	parsed, err := url.ParseRequestURI(webPath)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || !strings.HasPrefix(webPath, "/") || strings.HasPrefix(webPath, "//") || strings.ContainsAny(webPath, "\r\n") {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("网页路径须以单个 / 开始"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	supported := entry != nil && entry.conn != nil && entry.info.MachineWebProxy && entry.info.EncryptedControl
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 未连接或控制通道未加密，请先升级并连接"))
		return
	}
	probe, err := newServiceConsoleConn(a.hub, nodeID, service)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 无法访问本机网页: %w", err))
		return
	}
	_ = probe.Close()
	port, err := a.consoles.open(nodeID, service)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	expires := a.consoles.setWebPortalPath(nodeID, service, webPath)
	pageURL, err := a.consoleURL(r, port, webPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ticket, err := a.consoles.issueTicket(r, nodeID, service, webPath)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	writeJSON(w, http.StatusOK, a.consoles.consoleReply(r, nodeID, service, map[string]any{"url": pageURL, "ticket": ticket, "expires_at": expires}))
}
