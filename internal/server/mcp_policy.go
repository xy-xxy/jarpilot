package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
)

// mcpForbidden says why an MCP token may not send this request even when its
// account may, or returns "". Account and role changes (password resets
// included), Server backup and restore, and the browser-only proxies and
// consoles stay with signed-in browsers, so that a leaked token cannot lock
// out its owner, create accounts that outlive its revocation, or carry away
// the Agent token and child-server passwords. A read-only token reads no
// files outside the services: those include Agent configuration and system
// secrets.
func mcpForbidden(method, p string, readOnly bool) string {
	switch {
	case p == "/api/login", p == "/api/logout", p == "/api/db-proxy", p == "/api/users/password",
		strings.HasPrefix(p, "/api/crypto/"), strings.HasPrefix(p, "/api/files/"):
		return "这个接口只供浏览器和 Agent 使用，不能用 MCP 令牌调用"
	case p == "/api/mcp", strings.HasPrefix(p, "/api/mcp/"):
		return "MCP 令牌不能管理 MCP 设置和令牌，请超级管理员在网页上操作"
	case p == "/api/server/backup", p == "/api/server/restore":
		return "MCP 令牌不能下载或恢复控制端备份（备份含 Agent 令牌和下级控制端密码），请在网页上操作"
	case !safeMethod(method) && (p == "/api/users" || strings.HasPrefix(p, "/api/users/") || p == "/api/roles" || strings.HasPrefix(p, "/api/roles/")):
		return "MCP 令牌不能修改账号、密码和角色，请在网页上操作"
	}
	if !strings.HasPrefix(p, "/api/nodes/") {
		return ""
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(p, "/api/nodes/"), "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	rest := parts[1:]
	if matchSegments([]string{"resource-tune", "**"}, rest) {
		return "资源占用调整仅限超级管理员在网页上操作，不能用 MCP 令牌调用"
	}
	for _, pattern := range []string{"web-proxy/**", "services/*/console/**", "nginx/console/**"} {
		if matchSegments(strings.Split(pattern, "/"), rest) {
			return "网页代理和中间件控制台只能在浏览器里打开"
		}
	}
	if readOnly && matchSegments([]string{"machine-files", "**"}, rest) {
		return "只读 MCP 令牌不能读取机器上的任意文件；需要时请使用可操作的令牌"
	}
	return ""
}

// readOnlyPost reports POST requests that only read, which a read-only MCP
// token may send: reading a service file or an nginx configuration, at a
// local path. A Windows path such as \\host\share would make the Agent sign
// in to that host.
func readOnlyPost(r *http.Request) bool {
	if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/api/nodes/") {
		return false
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/nodes/"), "/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		return false
	}
	rest := parts[1:]
	if !matchSegments([]string{"services", "+", "files", "read"}, rest) && !matchSegments([]string{"nginx", "read"}, rest) {
		return false
	}
	// The path is in the body; read it and put it back for the handler.
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodySize+1))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data), r.Body))
	if err != nil || len(data) > maxRequestBodySize {
		return false
	}
	var body struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(data, &body) != nil {
		return false
	}
	return !remotePath(body.Path)
}

// remotePath reports a UNC or device path such as \\host\share or //host/share.
func remotePath(p string) bool {
	p = strings.TrimSpace(p)
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\/`) || strings.HasPrefix(p, `/\`)
}

// mcpClientAddress is the client address the LAN limit judges, or "" when it
// cannot be known: forwarding headers from a peer that is not a trusted
// proxy, or a chain through trusted proxies that names no client. Unknown is
// not LAN, so a reverse proxy in front of the Server does not make every
// client look local.
func mcpClientAddress(r *http.Request, trusted []string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.Trim(r.RemoteAddr, "[]")
	}
	forwarded := r.Header.Get("X-Forwarded-For")
	proxied := forwarded != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-IP") != ""
	if !trustedProxy(host, trusted) {
		if proxied {
			return ""
		}
		return host
	}
	chain := strings.Split(forwarded, ",")
	for i := len(chain) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.Trim(strings.TrimSpace(chain[i]), "[]"))
		if ip == nil {
			return ""
		}
		if !trustedProxy(ip.String(), trusted) {
			return ip.String()
		}
	}
	return ""
}
