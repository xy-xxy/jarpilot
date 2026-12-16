package server

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

// bearerToken returns the token of an "Authorization: Bearer" header.
func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

// lanAddress reports a loopback, private (RFC 1918, fc00::/7) or link-local
// client address.
func lanAddress(ip string) bool {
	parsed := net.ParseIP(ip)
	return parsed != nil && (parsed.IsLoopback() || parsed.IsPrivate() || parsed.IsLinkLocalUnicast())
}

// mcpPrincipal authenticates an MCP token. The token acts as its account with
// the account's current role and machine access; a read-only token only reads.
func (a *apiServer) mcpPrincipal(r *http.Request) (principal, error) {
	token, ok := bearerToken(r)
	if !ok {
		return principal{}, errMCPToken
	}
	if a.mcp == nil || a.accounts == nil {
		return principal{}, errMCPDisabled
	}
	settings, err := a.mcp.settings()
	if err != nil {
		return principal{}, err
	}
	if !settings.Enabled {
		return principal{}, errMCPDisabled
	}
	if settings.LANOnly && !lanAddress(mcpClientAddress(r, a.cfg.TrustedProxies)) {
		return principal{}, errMCPNotLAN
	}
	ip := clientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), a.cfg.TrustedProxies)
	t, err := a.mcp.use(token, ip, time.Now())
	if err != nil {
		return principal{}, err
	}
	return a.tokenPrincipal(t)
}

func (a *apiServer) tokenPrincipal(t mcpToken) (principal, error) {
	u, ok := a.accounts.record(t.Username)
	if !ok {
		return principal{}, errMCPToken
	}
	return principal{Username: u.Username, Role: a.accounts.baseRole(u.Role), RoleID: u.Role, Hash: u.Hash,
		MCPToken: t.ID, MCPName: t.Name, MCPHash: t.Hash, ReadOnly: t.ReadOnly}, nil
}

// refreshMCPPrincipal checks again, before each request a tool sends, that
// MCP is on and the token (including its current secret hash) and its account
// still exist, and picks up the token's current name and account's current role:
// one MCP call can send many requests over minutes.
func (a *apiServer) refreshMCPPrincipal(p principal) (principal, error) {
	t, err := a.mcp.current(p.MCPToken, p.MCPHash, time.Now())
	if err != nil {
		return principal{}, err
	}
	return a.tokenPrincipal(t)
}

var (
	errMCPReadOnly     = errors.New("这个 MCP 令牌只读，不能执行修改操作")
	errMCPUploadTicket = errors.New("大文件上传临时凭证无效、已过期，或原 MCP 令牌已失效，请重新调用 jarpilot_large_upload 获取")
)

type mcpUploadScopeError struct {
	who        principal
	targetPath string
}

func (e *mcpUploadScopeError) Error() string {
	return "该临时上传凭证仅限用于 POST " + e.targetPath + " 上传文件"
}

// mcpAPIBearerPrincipal authenticates a Bearer header on /api/... endpoints:
// either a permanent jpmcp_ token, or a short-lived jpupl_ ticket restricted
// to one upload endpoint path.
func (a *apiServer) mcpAPIBearerPrincipal(r *http.Request) (principal, error) {
	token, ok := bearerToken(r)
	if !ok {
		return principal{}, errMCPToken
	}
	if !strings.HasPrefix(token, mcpUploadTicketPrefix) {
		return a.mcpPrincipal(r)
	}
	if a.mcp == nil || a.accounts == nil {
		return principal{}, errMCPDisabled
	}
	settings, err := a.mcp.settings()
	if err != nil {
		return principal{}, err
	}
	if !settings.Enabled {
		return principal{}, errMCPDisabled
	}
	if settings.LANOnly && !lanAddress(mcpClientAddress(r, a.cfg.TrustedProxies)) {
		return principal{}, errMCPNotLAN
	}
	ip := clientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), a.cfg.TrustedProxies)
	ut, parentTok, err := a.mcp.useUploadTicket(token, ip, time.Now())
	if err != nil {
		if errors.Is(err, errMCPToken) {
			return principal{}, errMCPUploadTicket
		}
		return principal{}, err
	}
	p, err := a.tokenPrincipal(parentTok)
	if err != nil {
		return principal{}, errMCPUploadTicket
	}
	if p.ReadOnly {
		return principal{}, errMCPReadOnly
	}
	if !uploadRequest(r) || r.URL.Path != ut.targetPath {
		return principal{}, &mcpUploadScopeError{who: p, targetPath: ut.targetPath}
	}
	return p, nil
}
