package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"jarpilot/internal/spec"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

type handlerWithConsoles struct {
	http.Handler
	consoles *consolePortals
}

type consolePortal struct {
	server    *http.Server
	transport *http.Transport
	listen    net.Listener
	port      int
	timer     *time.Timer
	idleTimer *time.Timer
	idleAt    time.Time
	clients   map[net.Conn]struct{}
	expires   time.Time
	path      string
	// relayToken lets a parent Server reach this portal through this
	// Server's own web port (serveRelayed); relayActive counts those requests.
	relayToken  string
	relayActive int
}

type portalTrackedConn struct {
	net.Conn
	onClose func()
	once    sync.Once
}

func (c *portalTrackedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.onClose)
	return err
}

type portalTrackedListener struct {
	net.Listener
	onClose func(net.Conn)
	// tlsConfig, when set, serves HTTPS. TLS goes around the tracked
	// connection, so the HTTP server still gets a *tls.Conn and fills in
	// r.TLS: wrapped the other way, pages behind it looked like plain HTTP,
	// and their form posts and WebSockets were refused as cross-site.
	tlsConfig *tls.Config
}

func (l *portalTrackedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tracked := &portalTrackedConn{Conn: conn}
	var served net.Conn = tracked
	if l.tlsConfig != nil {
		served = tls.Server(tracked, l.tlsConfig)
	}
	// Report the connection the HTTP server counted in its ConnState.
	tracked.onClose = func() { l.onClose(served) }
	return served, nil
}

type machineWebPortalView struct {
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	ProxyPort int       `json:"proxy_port"`
	Path      string    `json:"path"`
	ExpiresAt time.Time `json:"expires_at"`
	IdleAt    time.Time `json:"idle_at,omitempty"`
	Clients   int       `json:"clients"`
}

const machineWebIdle = 10 * time.Minute
const machineWebMax = 2 * time.Hour
const machineWebMaxClients = 64

type consolePortals struct {
	mu       sync.Mutex
	api      *apiServer
	items    map[string]*consolePortal
	tickets  map[[32]byte]consoleAccess
	sessions map[[32]byte]consoleAccess
	closed   bool
}

type consoleAccess struct {
	nodeID  string
	service string
	session string
	path    string
	expires time.Time
}

const consoleLoginPath = "/_jarpilot/console-login"

// A parent Server opening a console here asks, with consoleRelayAsk: 1, for
// the portal's relay token, and then sends the page's requests to this
// Server's web port with the token in consoleRelayTokenHeader. It then needs
// to reach only the address it already uses for this Server, not the console
// ports: a port forwarder or proxy in between usually passes just that one.
const (
	consoleRelayAsk         = "X-JarPilot-Console-Relay"
	consoleRelayTokenHeader = "X-JarPilot-Console-Relay-Token"
)

type consoleRelayedKey struct{}

// consoleRelayed reports a page request that came through a parent Server,
// which has checked its origin against its own address (Host was set to
// this Server's address on the way).
func consoleRelayed(r *http.Request) bool {
	relayed, _ := r.Context().Value(consoleRelayedKey{}).(bool)
	return relayed
}

// consoleReply answers a console open request, with the relay token when a
// parent Server asks for it.
func (p *consolePortals) consoleReply(r *http.Request, nodeID, service string, reply map[string]any) map[string]any {
	if r.Header.Get(consoleRelayAsk) == "1" {
		p.mu.Lock()
		if item := p.items[nodeID+"\x00"+service]; item != nil {
			reply["relay"] = item.relayToken
		}
		p.mu.Unlock()
	}
	return reply
}

// serveRelayed serves a console page request a parent Server relays through
// this Server's web port: the portal's own ticket and cookie checks apply.
func (p *consolePortals) serveRelayed(w http.ResponseWriter, r *http.Request, token string) {
	if base := p.api.cfg.BasePath; base != "" {
		if r.URL.Path != base && !strings.HasPrefix(r.URL.Path, base+"/") {
			http.NotFound(w, r)
			return
		}
		next := *r.URL
		next.Path = strings.TrimPrefix(r.URL.Path, base)
		if next.Path == "" {
			next.Path = "/"
		}
		next.RawPath = ""
		r = r.Clone(r.Context())
		r.URL = &next
	}
	var key string
	var item *consolePortal
	p.mu.Lock()
	for name, candidate := range p.items {
		if candidate.relayToken != "" && subtle.ConstantTimeCompare([]byte(candidate.relayToken), []byte(token)) == 1 {
			key, item = name, candidate
			break
		}
	}
	if item != nil {
		item.relayActive++
		if item.idleTimer != nil {
			item.idleAt = time.Time{}
			item.idleTimer.Stop()
		}
	}
	p.mu.Unlock()
	if item == nil {
		// A page of this Server's own child, relayed further up.
		if relay := p.api.childRelayByToken(token); relay != nil {
			r.Header.Del(consoleRelayTokenHeader)
			relay.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), consoleRelayedKey{}, true)))
			return
		}
		http.Error(w, "下级控制端上的这个页面已关闭，请回到 JarPilot 重新打开", http.StatusGone)
		return
	}
	defer func() {
		p.mu.Lock()
		item.relayActive--
		if p.items[key] == item && item.idleTimer != nil && item.relayActive == 0 && len(item.clients) == 0 {
			item.idleAt = time.Now().Add(machineWebIdle)
			item.idleTimer.Reset(machineWebIdle)
		}
		p.mu.Unlock()
	}()
	r.Header.Del(consoleRelayTokenHeader)
	item.server.Handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), consoleRelayedKey{}, true)))
}

func pruneConsoleAccess(items map[[32]byte]consoleAccess) {
	var oldestKey [32]byte
	var oldest time.Time
	for key, access := range items {
		if time.Now().After(access.expires) {
			delete(items, key)
			continue
		}
		if oldest.IsZero() || access.expires.Before(oldest) {
			oldestKey, oldest = key, access.expires
		}
	}
	if len(items) >= maxSessions {
		delete(items, oldestKey)
	}
}

func newConsolePortals(a *apiServer) *consolePortals {
	return &consolePortals{api: a, items: make(map[string]*consolePortal), tickets: make(map[[32]byte]consoleAccess), sessions: make(map[[32]byte]consoleAccess)}
}

func (p *consolePortals) Close() {
	p.mu.Lock()
	p.closed = true
	items := p.items
	p.items = nil
	p.tickets = nil
	p.sessions = nil
	p.mu.Unlock()
	for _, item := range items {
		if item.timer != nil {
			item.timer.Stop()
		}
		if item.idleTimer != nil {
			item.idleTimer.Stop()
		}
		for conn := range item.clients {
			_ = conn.Close()
		}
		_ = item.server.Close()
		if item.transport != nil {
			item.transport.CloseIdleConnections()
		}
	}
}

func (p *consolePortals) closePortal(key string) bool {
	p.mu.Lock()
	item := p.items[key]
	if item != nil {
		delete(p.items, key)
		if item.timer != nil {
			item.timer.Stop()
		}
		if item.idleTimer != nil {
			item.idleTimer.Stop()
		}
		parts := strings.SplitN(key, "\x00", 2)
		if len(parts) == 2 {
			for ticket, access := range p.tickets {
				if access.nodeID == parts[0] && access.service == parts[1] {
					delete(p.tickets, ticket)
				}
			}
			for session, access := range p.sessions {
				if access.nodeID == parts[0] && access.service == parts[1] {
					delete(p.sessions, session)
				}
			}
		}
	}
	p.mu.Unlock()
	if item == nil {
		return false
	}
	for conn := range item.clients {
		_ = conn.Close()
	}
	_ = item.server.Close()
	if item.transport != nil {
		item.transport.CloseIdleConnections()
	}
	return true
}

func (p *consolePortals) webConnState(key string, conn net.Conn, state http.ConnState) {
	p.mu.Lock()
	item := p.items[key]
	if item == nil || item.idleTimer == nil {
		p.mu.Unlock()
		return
	}
	reject := false
	switch state {
	case http.StateNew:
		if len(item.clients) >= machineWebMaxClients {
			reject = true
		} else {
			item.clients[conn] = struct{}{}
			item.idleAt = time.Time{}
			item.idleTimer.Stop()
		}
	case http.StateClosed:
		delete(item.clients, conn)
		if len(item.clients) == 0 && item.relayActive == 0 {
			item.idleAt = time.Now().Add(machineWebIdle)
			item.idleTimer.Reset(machineWebIdle)
		}
	case http.StateHijacked:
		// A live WebSocket remains counted until this portal is closed.
	}
	p.mu.Unlock()
	if reject {
		_ = conn.Close()
	}
}

func (p *consolePortals) setWebPortalPath(nodeID, service, path string) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if item := p.items[nodeID+"\x00"+service]; item != nil {
		item.path = path
		return item.expires
	}
	return time.Time{}
}

func (p *consolePortals) machineWebPortals(nodeID string) []machineWebPortalView {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []machineWebPortalView{}
	prefix := nodeID + "\x00@web:"
	for key, item := range p.items {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		host, rawPort, err := net.SplitHostPort(strings.TrimPrefix(key, prefix))
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(rawPort)
		if err != nil {
			continue
		}
		out = append(out, machineWebPortalView{Host: host, Port: port, ProxyPort: item.port, Path: item.path, ExpiresAt: item.expires, IdleAt: item.idleAt, Clients: len(item.clients) + item.relayActive})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProxyPort < out[j].ProxyPort })
	return out
}

func (p *consolePortals) consoleAllowed(principal principal, service string) bool {
	if strings.HasPrefix(service, "@web:") {
		return p.api.machineWebAllowedPrincipal(principal)
	}
	if service == "@crest" {
		return p.api.consoleRoleAllowed(principal, "/api/nodes/n/nginx/console", canManageProxy)
	}
	return p.api.consoleRoleAllowed(principal, "/api/nodes/n/services/s/console", canAddService)
}

// consoleRoleAllowed judges a console page and each request through it the
// way the request that opened it was judged: by the role's effective role
// for that request and the operation it needs, so that a role granted the
// operation beyond its base is not turned away once the page opens.
func (a *apiServer) consoleRoleAllowed(p principal, path string, allowed func(role string) bool) bool {
	if a.accounts == nil {
		return allowed(p.Role)
	}
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	return allowed(a.accounts.effectiveRole(roleID, p.Role, http.MethodPost, path)) && a.accounts.actionAllowed(roleID, http.MethodPost, path)
}

func (a *apiServer) handleServiceConsole(w http.ResponseWriter, r *http.Request, nodeID, service string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !canAddService(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权打开中间件控制台"))
		return
	}
	data, err := a.hub.Call(nodeID, proto.ActionGet, service, nil)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var result struct {
		Spec   spec.ServiceSpec    `json:"spec"`
		Status proto.ServiceStatus `json:"status"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if result.Spec.Kind != "nacos" && result.Spec.Kind != "minio" && result.Spec.Kind != "rustfs" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("该服务没有原生 Web 控制台"))
		return
	}
	if result.Status.State != proto.StateRunning {
		writeErr(w, http.StatusConflict, fmt.Errorf("请先启动该服务"))
		return
	}
	probe, err := newServiceConsoleConn(a.hub, nodeID, service)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 无法连接中间件控制台: %w", err))
		return
	}
	_ = probe.Close()
	port, err := a.consoles.open(nodeID, service)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	path := "/"
	if result.Spec.Kind == "nacos" && result.Spec.NacosMajor == 2 {
		path = "/nacos/"
	}
	consoleURL, err := a.consoleURL(r, port, path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ticket, err := a.consoles.issueTicket(r, nodeID, service, path)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	writeJSON(w, http.StatusOK, a.consoles.consoleReply(r, nodeID, service, map[string]any{"url": consoleURL, "ticket": ticket}))
}

func (a *apiServer) consoleURL(r *http.Request, port int, path string) (string, error) {
	host := r.Host
	if split, _, err := net.SplitHostPort(host); err == nil {
		host = split
	}
	if strings.Trim(host, "[]") == "" {
		return "", fmt.Errorf("访问域名无效")
	}
	scheme := "http"
	if a.cfg.tlsEnabled() || secureBrowserCookie(r, a.cfg.TrustedProxies) {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port)) + path, nil
}

func (a *apiServer) handleCrestConsole(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !canManageProxy(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权打开 Crest 页面"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	supported := entry != nil && entry.conn != nil && entry.info.CrestConsole
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 尚不支持 Crest 页面，请先升级并连接"))
		return
	}
	data, err := a.hub.Call(nodeID, proto.ActionNginxGet, "", nil)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var info struct {
		Configured bool `json:"configured"`
		Running    bool `json:"running"`
		Config     struct {
			Type string `json:"type"`
		} `json:"config"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if !info.Configured || info.Config.Type != "crest" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("该机器未配置 Crest"))
		return
	}
	if !info.Running {
		writeErr(w, http.StatusConflict, fmt.Errorf("请先启动 Crest"))
		return
	}
	metaData, err := a.hub.Call(nodeID, proto.ActionCrestConsoleInfo, "", nil)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var meta struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(metaData, &meta); err != nil || !strings.HasPrefix(meta.Path, "/ui?") {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 返回的 Crest 页面路径无效"))
		return
	}
	probe, err := newServiceConsoleConn(a.hub, nodeID, "@crest")
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 无法连接 Crest 页面: %w", err))
		return
	}
	_ = probe.Close()
	port, err := a.consoles.open(nodeID, "@crest")
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	consoleURL, err := a.consoleURL(r, port, meta.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ticket, err := a.consoles.issueTicket(r, nodeID, "@crest", meta.Path)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err)
		return
	}
	writeJSON(w, http.StatusOK, a.consoles.consoleReply(r, nodeID, "@crest", map[string]any{"url": consoleURL, "ticket": ticket}))
}

func (p *consolePortals) issueTicket(r *http.Request, nodeID, service, path string) (string, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || len(cookie.Value) < 32 {
		return "", fmt.Errorf("登录会话已失效，请重新登录")
	}
	ticket, err := randomSessionValue()
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return "", fmt.Errorf("控制端正在停止")
	}
	pruneConsoleAccess(p.tickets)
	p.tickets[sha256.Sum256([]byte(ticket))] = consoleAccess{nodeID: nodeID, service: service, session: cookie.Value, path: path, expires: time.Now().Add(time.Minute)}
	return ticket, nil
}

func (p *consolePortals) consolePrincipal(r *http.Request, nodeID, service string) (principal, bool) {
	if current, ok := p.api.sessions.lookup(r, p.api.accounts); ok {
		return current, true // Existing browser sessions and unencrypted API clients remain compatible.
	}
	cookie, err := r.Cookie(consoleCookieName(nodeID, service))
	if err != nil {
		return principal{}, false
	}
	p.mu.Lock()
	access, ok := p.sessions[sha256.Sum256([]byte(cookie.Value))]
	if ok && time.Now().After(access.expires) {
		delete(p.sessions, sha256.Sum256([]byte(cookie.Value)))
		ok = false
	}
	p.mu.Unlock()
	if !ok || access.nodeID != nodeID || access.service != service {
		return principal{}, false
	}
	check := r.Clone(r.Context())
	check.Header = r.Header.Clone()
	check.Header.Set("Cookie", sessionCookieName+"="+access.session)
	return p.api.sessions.lookup(check, p.api.accounts)
}

func consoleCookieName(nodeID, service string) string {
	key := sha256.Sum256([]byte(nodeID + "\x00" + service))
	return fmt.Sprintf("jarpilot_console_%x", key[:8])
}

func (p *consolePortals) exchangeTicket(w http.ResponseWriter, r *http.Request, nodeID, service string) {
	if r.Method == http.MethodGet {
		nonce, err := randomSessionValue()
		if err != nil {
			http.Error(w, "授权页不可用", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; form-action 'self'; base-uri 'none'")
		_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh"><meta charset="utf-8"><title>正在打开控制台</title><body><p>正在打开控制台…</p><form method="post" action="%s"><input type="hidden" name="ticket"></form><script nonce="%s">const ticket=location.hash.slice(1);history.replaceState(null,'',location.pathname);if(ticket){document.forms[0].elements.ticket.value=ticket;document.forms[0].submit()}else{document.querySelector('p').textContent='授权凭据缺失，请返回 JarPilot 重试'}</script></body></html>`, consoleLoginPath, nonce)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "仅支持 POST", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "授权请求无效", http.StatusBadRequest)
		return
	}
	ticket := r.PostForm.Get("ticket")
	if len(ticket) < 32 || len(ticket) > 128 {
		http.Error(w, "授权凭据无效或已过期", http.StatusUnauthorized)
		return
	}
	key := sha256.Sum256([]byte(ticket))
	p.mu.Lock()
	access, ok := p.tickets[key]
	delete(p.tickets, key)
	p.mu.Unlock()
	if !ok || access.nodeID != nodeID || access.service != service || time.Now().After(access.expires) {
		http.Error(w, "授权凭据无效或已过期", http.StatusUnauthorized)
		return
	}
	check := r.Clone(r.Context())
	check.Header = r.Header.Clone()
	check.Header.Set("Cookie", sessionCookieName+"="+access.session)
	principal, valid := p.api.sessions.lookup(check, p.api.accounts)
	allowed := p.consoleAllowed(principal, service)
	if !valid || !allowed || !p.api.canViewNode(principal, nodeID) {
		http.Error(w, "登录会话已失效或权限不足", http.StatusUnauthorized)
		return
	}
	value, err := randomSessionValue()
	if err != nil {
		http.Error(w, "授权失败", http.StatusInternalServerError)
		return
	}
	access.expires = time.Now().Add(sessionLifetime)
	p.mu.Lock()
	pruneConsoleAccess(p.sessions)
	p.sessions[sha256.Sum256([]byte(value))] = access
	p.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: consoleCookieName(nodeID, service), Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: p.api.cfg.tlsEnabled(), MaxAge: int(sessionLifetime.Seconds())})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, access.path, http.StatusSeeOther)
}

func (p *consolePortals) open(nodeID, service string) (int, error) {
	key := nodeID + "\x00" + service
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, fmt.Errorf("控制端正在停止")
	}
	if item := p.items[key]; item != nil {
		return item.port, nil
	}
	if strings.HasPrefix(service, "@web:") {
		webCount := 0
		for name := range p.items {
			if strings.Contains(name, "\x00@web:") {
				webCount++
			}
		}
		if webCount >= 8 {
			return 0, fmt.Errorf("同时最多开启 8 条机器网页代理")
		}
	}
	if len(p.items) >= 64 {
		return 0, fmt.Errorf("原生控制台端口已用完")
	}
	bindHost, _, err := net.SplitHostPort(p.api.cfg.ListenAddr)
	if err != nil {
		return 0, err
	}
	start := p.api.cfg.ConsolePortStart
	if start == 0 { // NewHandler test setups need the same default as loaded configurations.
		start = 17800
	}
	var listener net.Listener
	port := 0
	for offset := 0; offset < 64; offset++ {
		candidate := start + offset
		listener, err = net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(candidate)))
		if err == nil {
			port = candidate
			break
		}
	}
	if listener == nil || port == 0 {
		return 0, fmt.Errorf("无法监听控制台端口 %d–%d: %w", start, start+63, err)
	}
	var cert tls.Certificate
	if p.api.cfg.tlsEnabled() {
		cert, err = tls.LoadX509KeyPair(p.api.cfg.tlsFiles())
		if err != nil {
			_ = listener.Close()
			return 0, fmt.Errorf("控制台 TLS 证书无效: %w", err)
		}
	}
	relayToken, err := randomSessionValue()
	if err != nil {
		_ = listener.Close()
		return 0, err
	}
	proxy, transport := p.proxy(nodeID, service)
	srv := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	item := &consolePortal{server: srv, transport: transport, listen: listener, port: port, relayToken: relayToken}
	if strings.HasPrefix(service, "@web:") {
		item.clients = make(map[net.Conn]struct{})
		item.expires = time.Now().Add(machineWebMax)
		item.idleAt = time.Now().Add(machineWebIdle)
		item.timer = time.AfterFunc(machineWebMax, func() { p.closePortal(key) })
		item.idleTimer = time.AfterFunc(machineWebIdle, func() { p.closePortal(key) })
		srv.ConnState = func(conn net.Conn, state http.ConnState) { p.webConnState(key, conn, state) }
	}
	p.items[key] = item
	go func() {
		var serveErr error
		if strings.HasPrefix(service, "@web:") {
			tracked := &portalTrackedListener{Listener: listener, onClose: func(conn net.Conn) { p.webConnState(key, conn, http.StateClosed) }}
			if p.api.cfg.tlsEnabled() {
				tracked.tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
			}
			serveErr = srv.Serve(tracked)
		} else if p.api.cfg.tlsEnabled() {
			certFile, keyFile := p.api.cfg.tlsFiles()
			serveErr = srv.ServeTLS(listener, certFile, keyFile)
		} else {
			serveErr = srv.Serve(listener)
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			log.Printf("中间件控制台 %s/%s 端口 %d 退出: %v", nodeID, service, port, serveErr)
		}
	}()
	return port, nil
}

func (p *consolePortals) proxy(nodeID, service string) (http.Handler, *http.Transport) {
	transport := &http.Transport{
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     20 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := newServiceConsoleConn(p.api.hub, nodeID, service)
			if err != nil {
				return nil, err
			}
			if ctx.Err() != nil {
				_ = conn.Close()
				return nil, ctx.Err()
			}
			return conn, nil
		},
	}
	target := &url.URL{Scheme: "http", Host: "agent.invalid"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport
	if strings.HasPrefix(service, "@web:") {
		director := proxy.Director
		upstream := strings.TrimPrefix(service, "@web:")
		proxy.Director = func(req *http.Request) { director(req); req.Host = upstream }
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		log.Printf("中间件控制台 %s/%s 转发失败: %v", nodeID, service, err)
		http.Error(w, "中间件控制台暂不可用", http.StatusBadGateway)
	}
	proxy.ModifyResponse = keepRedirectInProxy
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.URL.Path == consoleLoginPath {
			p.exchangeTicket(w, r, nodeID, service)
			return
		}
		principal, ok := p.consolePrincipal(r, nodeID, service)
		allowed := p.consoleAllowed(principal, service)
		if !ok || !allowed || !p.api.canViewNode(principal, nodeID) {
			http.Error(w, "请先登录 JarPilot 并使用有权限的账号", http.StatusUnauthorized)
			return
		}
		if !safeMethod(r.Method) || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			if !consoleRelayed(r) && !requestOriginAllowed(r, nil) {
				http.Error(w, "拒绝跨站请求", http.StatusForbidden)
				return
			}
		}
		// Never forward JarPilot's own session cookie or CSRF token to middleware.
		cookies := r.Cookies()
		r.Header.Del("Cookie")
		for _, cookie := range cookies {
			if cookie.Name != sessionCookieName && !strings.HasPrefix(cookie.Name, "jarpilot_console_") {
				r.AddCookie(cookie)
			}
		}
		r.Header.Del("X-JarPilot-CSRF")
		r.Header.Del("X-JarPilot-Token")
		r.Header.Del("X-Forwarded-For")
		r.Header.Del("X-Forwarded-Host")
		r.Header.Del("X-Forwarded-Proto")
		r.Header.Del("Forwarded")
		proxy.ServeHTTP(w, withBrowserOrigin(r, p.api.cfg.tlsEnabled()))
	}), transport
}

// browserOriginKey carries, on a request a page port received, the scheme
// and address the browser opened.
type browserOriginKey struct{}

// withBrowserOrigin records the address the browser opened. secure says the
// page port serves HTTPS: it does exactly when the Server has a certificate,
// and r.TLS cannot tell, since a machine web page port wraps its connections
// to count them.
func withBrowserOrigin(r *http.Request, secure bool) *http.Request {
	scheme := "http"
	if secure || r.TLS != nil {
		scheme = "https"
	}
	return r.WithContext(context.WithValue(r.Context(), browserOriginKey{}, &url.URL{Scheme: scheme, Host: r.Host}))
}

// keepRedirectInProxy keeps a page's absolute redirects on the address the
// browser opened, as a reverse proxy does: a redirect to that address, or to
// the address the request was forwarded to, gets the browser's scheme and
// address. A middleware or machine web page is reached over plain HTTP under
// its own name and builds absolute addresses from them. Followed as given,
// the browser would leave the page port for an address it often cannot
// reach; and with HTTPS on, the page port speaks only HTTPS and browsers stop
// a form submission whose redirects go from HTTPS to HTTP, which left the
// ticket page at "正在打开控制台…".
func keepRedirectInProxy(resp *http.Response) error {
	origin, _ := resp.Request.Context().Value(browserOriginKey{}).(*url.URL)
	location := resp.Header.Get("Location")
	if origin == nil || location == "" {
		return nil
	}
	u, err := url.Parse(location)
	if err != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return nil
	}
	target := authority(u.Scheme, u.Host)
	sameForwarded := target == authority("http", resp.Request.Host)
	if !sameForwarded && resp.Request.URL != nil && resp.Request.URL.Scheme != "" {
		sameForwarded = target == authority(resp.Request.URL.Scheme, resp.Request.Host)
	}
	if target != authority(origin.Scheme, origin.Host) && !sameForwarded {
		return nil
	}
	if strings.EqualFold(u.Scheme, origin.Scheme) && strings.EqualFold(u.Host, origin.Host) {
		return nil
	}
	u.Scheme, u.Host = origin.Scheme, origin.Host
	resp.Header.Set("Location", u.String())
	return nil
}

// authority is host:port in lower case, with the scheme's default port when
// none is given.
func authority(scheme, hostport string) string {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port = strings.Trim(hostport, "[]"), "80"
		if strings.EqualFold(scheme, "https") {
			port = "443"
		}
	}
	return strings.ToLower(net.JoinHostPort(host, port))
}
