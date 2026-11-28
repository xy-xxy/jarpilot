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
		MCPToken: t.ID, MCPName: t.Name, ReadOnly: t.ReadOnly}, nil
}

// refreshMCPPrincipal checks again, before each request a tool sends, that
// MCP is on and the token and its account still exist, and picks up the
// account's current role: one MCP call can send many requests over minutes.
func (a *apiServer) refreshMCPPrincipal(p principal) (principal, error) {
	t, err := a.mcp.current(p.MCPToken, time.Now())
	if err != nil {
		return principal{}, err
	}
	return a.tokenPrincipal(t)
}

var errMCPReadOnly = errors.New("这个 MCP 令牌只读，不能执行修改操作")
