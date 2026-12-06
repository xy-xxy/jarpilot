package server

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A child controller opens middleware consoles and machine web pages on its
// own ports. The browser may not reach those, so this server relays each such
// port through one of its console ports. A child from 0.67.3 also serves them
// through its web address (consoleRelayTokenHeader), so this server needs to
// reach only that address; an older child's console port is reached on the
// host this server is configured with, whatever host the child names.
//
// The child's portal checks its own one-time ticket and cookie, but it only
// knows the shared child account. The relay therefore adds this server's own
// check, as local portals do: the browser exchanges a second ticket, bound to
// its login here, for a relay cookie, and every request re-validates that
// login and its permission for the machine. Only cookies the child set through
// this relay are passed on, so this server's cookies never reach the child.
const childRelayIdle = 30 * time.Minute

type childRelayAccess struct {
	session string
	expires time.Time
}

type childRelay struct {
	api      *apiServer
	childID  string
	fullID   string
	kind     string // service | web | crest
	cookie   string
	server   *http.Server
	listener net.Listener
	port     int
	proxy    *httputil.ReverseProxy
	// direct: the page goes to the child's console port (an older child).
	direct string
	// relayToken lets a Server above this one reach this relay through this
	// Server's web address, as it reaches consoles here (serveRelayed).
	relayToken string

	mu       sync.Mutex
	active   int
	lastUsed time.Time
	tickets  map[[32]byte]childRelayAccess
	sessions map[[32]byte]childRelayAccess
	cookies  map[string]bool // cookie names the child set through this relay
}

type childRelays struct {
	mu     sync.Mutex
	items  map[string]*childRelay
	closed bool
}

// childConsoleKind names what a forwarded request opens, or "" if nothing.
func childConsoleKind(r *http.Request, rest []string) string {
	if r.Method != http.MethodPost {
		return ""
	}
	switch {
	case len(rest) == 3 && rest[0] == "services" && rest[2] == "console":
		return "service"
	case len(rest) == 1 && rest[0] == "web-proxy":
		return "web"
	case len(rest) == 2 && rest[0] == "nginx" && rest[1] == "console":
		return "crest"
	}
	return ""
}

// allowed applies the checks of consolePortals.consoleAllowed to p.
func (relay *childRelay) allowed(p principal) bool {
	if p.Role == "" || !relay.api.canViewNode(p, relay.fullID) {
		return false
	}
	switch relay.kind {
	case "web":
		return relay.api.machineWebAllowedPrincipal(p)
	case "crest":
		return relay.api.consoleRoleAllowed(p, "/api/nodes/n/nginx/console", canManageProxy)
	default:
		return relay.api.consoleRoleAllowed(p, "/api/nodes/n/services/s/console", canAddService)
	}
}

func (relay *childRelay) principal(session string) (principal, bool) {
	check := &http.Request{Header: http.Header{"Cookie": {sessionCookieName + "=" + session}}}
	p, ok := relay.api.sessions.lookup(check, relay.api.accounts)
	return p, ok && relay.allowed(p)
}

func pruneRelayAccess(items map[[32]byte]childRelayAccess) {
	now := time.Now()
	for key, item := range items {
		if now.After(item.expires) {
			delete(items, key)
		}
	}
}

func (relay *childRelay) issueTicket(session string) (string, error) {
	ticket, err := randomSessionValue()
	if err != nil {
		return "", err
	}
	relay.mu.Lock()
	pruneRelayAccess(relay.tickets)
	relay.tickets[sha256.Sum256([]byte(ticket))] = childRelayAccess{session: session, expires: time.Now().Add(time.Minute)}
	relay.mu.Unlock()
	return ticket, nil
}

func (relay *childRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r = withBrowserOrigin(r, relay.api.cfg.tlsEnabled()) // for keepRedirectInProxy
	relay.mu.Lock()
	relay.active++
	relay.lastUsed = time.Now()
	relay.mu.Unlock()
	defer func() {
		relay.mu.Lock()
		relay.active--
		relay.lastUsed = time.Now()
		relay.mu.Unlock()
	}()
	w.Header().Set("Cache-Control", "no-store")
	// The child takes this server's word for where a relayed page came from:
	// on the way, Host becomes the child's address. A page relayed from a
	// Server above was checked there in the same way.
	if (!safeMethod(r.Method) || strings.EqualFold(r.Header.Get("Upgrade"), "websocket")) && !consoleRelayed(r) && !requestOriginAllowed(r, nil) {
		http.Error(w, "拒绝跨站请求", http.StatusForbidden)
		return
	}
	if r.URL.Path == consoleLoginPath && r.Method == http.MethodPost {
		relay.login(w, r)
		return
	}
	if r.URL.Path == consoleLoginPath && r.Method == http.MethodGet {
		relay.proxy.ServeHTTP(w, r) // the child's static bridge page
		return
	}
	cookie, err := r.Cookie(relay.cookie)
	if err != nil {
		http.Error(w, "登录已失效或无权访问，请回到 JarPilot 重新打开", http.StatusUnauthorized)
		return
	}
	relay.mu.Lock()
	access, ok := relay.sessions[sha256.Sum256([]byte(cookie.Value))]
	relay.mu.Unlock()
	if !ok || time.Now().After(access.expires) {
		http.Error(w, "登录已失效或无权访问，请回到 JarPilot 重新打开", http.StatusUnauthorized)
		return
	}
	if _, ok := relay.principal(access.session); !ok {
		http.Error(w, "登录已失效或无权访问，请回到 JarPilot 重新打开", http.StatusUnauthorized)
		return
	}
	relay.proxy.ServeHTTP(w, r)
}

// login takes "<child ticket>.<relay ticket>" from the child's bridge page,
// checks the relay ticket here and passes the child's ticket on.
func (relay *childRelay) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "授权请求无效", http.StatusBadRequest)
		return
	}
	combined := r.PostForm.Get("ticket")
	dot := strings.LastIndex(combined, ".")
	if dot <= 0 {
		http.Error(w, "授权凭据无效或已过期", http.StatusUnauthorized)
		return
	}
	childTicket, ticket := combined[:dot], combined[dot+1:]
	key := sha256.Sum256([]byte(ticket))
	relay.mu.Lock()
	access, ok := relay.tickets[key]
	delete(relay.tickets, key)
	relay.mu.Unlock()
	if !ok || time.Now().After(access.expires) {
		http.Error(w, "授权凭据无效或已过期", http.StatusUnauthorized)
		return
	}
	if _, valid := relay.principal(access.session); !valid {
		http.Error(w, "登录会话已失效或权限不足", http.StatusUnauthorized)
		return
	}
	value, err := randomSessionValue()
	if err != nil {
		http.Error(w, "授权失败", http.StatusInternalServerError)
		return
	}
	access.expires = time.Now().Add(sessionLifetime)
	relay.mu.Lock()
	pruneRelayAccess(relay.sessions)
	relay.sessions[sha256.Sum256([]byte(value))] = access
	relay.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: relay.cookie, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: relay.api.cfg.tlsEnabled(), MaxAge: int(sessionLifetime.Seconds())})
	form := url.Values{"ticket": {childTicket}}.Encode()
	r.Body = io.NopCloser(strings.NewReader(form))
	r.ContentLength = int64(len(form))
	r.Header.Set("Content-Length", strconv.Itoa(len(form)))
	r.Header.Del("Cookie")
	relay.proxy.ServeHTTP(w, r)
}

// filterCookies keeps only the cookies the child set through this relay.
func (relay *childRelay) filterCookies(header http.Header) {
	request := &http.Request{Header: header}
	cookies := request.Cookies()
	header.Del("Cookie")
	relay.mu.Lock()
	defer relay.mu.Unlock()
	var kept []string
	for _, cookie := range cookies {
		if relay.cookies[cookie.Name] {
			kept = append(kept, cookie.Name+"="+cookie.Value)
		}
	}
	if len(kept) > 0 {
		header.Set("Cookie", strings.Join(kept, "; "))
	}
}

func (relay *childRelay) rememberCookies(resp *http.Response) error {
	relay.mu.Lock()
	defer relay.mu.Unlock()
	for _, cookie := range resp.Cookies() {
		if cookie.Name != relay.cookie && len(relay.cookies) < 64 {
			relay.cookies[cookie.Name] = true
		}
	}
	return nil
}

// childRelayFor relays the child's console at target, through the child's
// web address when token is set.
func (a *apiServer) childRelayFor(state *childState, target *url.URL, fullID, kind, token string) (*childRelay, error) {
	a.children.mu.Lock()
	relays := a.children.relays
	if relays == nil {
		relays = &childRelays{items: map[string]*childRelay{}}
		a.children.relays = relays
	}
	a.children.mu.Unlock()
	key := state.cfg.ID + "\x00" + target.Scheme + "://" + target.Host + "\x00" + fullID + "\x00" + kind
	if token != "" {
		key = state.cfg.ID + "\x00relay\x00" + token + "\x00" + fullID + "\x00" + kind
	}
	relays.mu.Lock()
	defer relays.mu.Unlock()
	if relays.closed {
		return nil, fmt.Errorf("控制端正在停止")
	}
	if item := relays.items[key]; item != nil {
		item.mu.Lock()
		item.lastUsed = time.Now()
		item.mu.Unlock()
		return item, nil
	}
	if len(relays.items) >= 32 {
		return nil, fmt.Errorf("同时最多转接 32 个下级控制端页面端口")
	}
	bindHost, _, err := net.SplitHostPort(a.cfg.ListenAddr)
	if err != nil {
		return nil, err
	}
	start := a.cfg.ConsolePortStart
	if start == 0 {
		start = 17800
	}
	var listener net.Listener
	port := 0
	for offset := 63; offset >= 0; offset-- { // from the top, leaving low ports to local consoles
		candidate := start + offset
		listener, err = net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(candidate)))
		if err == nil {
			port = candidate
			break
		}
	}
	if listener == nil {
		return nil, fmt.Errorf("无法监听控制台端口 %d–%d: %w", start, start+63, err)
	}
	if a.cfg.tlsEnabled() {
		cert, err := tls.LoadX509KeyPair(a.cfg.tlsFiles())
		if err != nil {
			_ = listener.Close()
			return nil, fmt.Errorf("控制台 TLS 证书无效: %w", err)
		}
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	}
	relayToken, err := randomSessionValue()
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	sum := sha256.Sum256([]byte(key))
	relay := &childRelay{api: a, childID: state.cfg.ID, fullID: fullID, kind: kind, listener: listener, port: port, lastUsed: time.Now(), relayToken: relayToken,
		cookie: fmt.Sprintf("jarpilot_relay_%x", sum[:8]), tickets: map[[32]byte]childRelayAccess{}, sessions: map[[32]byte]childRelayAccess{}, cookies: map[string]bool{}}
	origin := &url.URL{Scheme: target.Scheme, Host: target.Host}
	if token != "" {
		base := state.client.base
		origin = &url.URL{Scheme: base.Scheme, Host: base.Host, Path: base.Path}
	} else {
		relay.direct = target.Host
	}
	proxy := httputil.NewSingleHostReverseProxy(origin)
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		director(r)
		relay.filterCookies(r.Header)
		r.Header.Del(consoleRelayTokenHeader)
		if token != "" {
			// A forwarder or proxy in front of the child routes by its own name.
			r.Host = origin.Host
			r.Header.Set(consoleRelayTokenHeader, token)
		} else if consoleRelayed(r) {
			// Relayed from a Server above, which checked where the page came
			// from; Host is now this Server's address, which an older child
			// would compare the page's origin with.
			r.Header.Del("Origin")
			r.Header.Del("Referer")
			r.Header.Del("Sec-Fetch-Site")
		}
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		if err := relay.rememberCookies(resp); err != nil {
			return err
		}
		return keepRedirectInProxy(resp)
	}
	proxy.Transport = state.client.http.Transport
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		message := "下级控制端页面不可达: " + err.Error()
		if relay.direct != "" {
			message += "。下级控制端版本较旧，一级要能直接访问下级的 " + relay.direct + "；把下级升级到 0.67.3 或更新的版本后，只需能访问下级的网页地址"
		}
		http.Error(w, message, http.StatusBadGateway)
	}
	relay.proxy = proxy
	relay.server = &http.Server{Handler: relay, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	relays.items[key] = relay
	go func() {
		if err := relay.server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("下级控制端页面转接端口 %d 退出: %v", port, err)
		}
	}()
	go relays.expire(key, relay)
	return relay, nil
}

func (relays *childRelays) expire(key string, item *childRelay) {
	for {
		time.Sleep(time.Minute)
		item.mu.Lock()
		idle := item.active == 0 && time.Since(item.lastUsed) > childRelayIdle
		item.mu.Unlock()
		relays.mu.Lock()
		if relays.items[key] != item {
			relays.mu.Unlock()
			return
		}
		if idle {
			delete(relays.items, key)
			relays.mu.Unlock()
			_ = item.server.Close()
			return
		}
		relays.mu.Unlock()
	}
}

// closeChild closes the relays of one child (removed or reconfigured).
func (relays *childRelays) closeChild(childID string) {
	if relays == nil {
		return
	}
	relays.mu.Lock()
	var closing []*childRelay
	for key, item := range relays.items {
		if item.childID == childID {
			closing = append(closing, item)
			delete(relays.items, key)
		}
	}
	relays.mu.Unlock()
	for _, item := range closing {
		_ = item.server.Close()
	}
}

func (relays *childRelays) closeAll() {
	if relays == nil {
		return
	}
	relays.mu.Lock()
	relays.closed = true
	items := relays.items
	relays.items = map[string]*childRelay{}
	relays.mu.Unlock()
	for _, item := range items {
		_ = item.server.Close()
	}
}

// relayConsoleURL rewrites a child's {"url", "ticket"} console answer so the
// browser opens it through this server, adding this server's own ticket.
func (a *apiServer) relayConsoleURL(r *http.Request, state *childState, fullID, kind string, data []byte) ([]byte, error) {
	var reply map[string]json.RawMessage
	if json.Unmarshal(data, &reply) != nil {
		return nil, fmt.Errorf("下级控制端返回的页面地址无效")
	}
	var raw, childTicket string
	if json.Unmarshal(reply["url"], &raw) != nil || raw == "" {
		return nil, fmt.Errorf("下级控制端返回的页面地址无效")
	}
	if json.Unmarshal(reply["ticket"], &childTicket) != nil || childTicket == "" || strings.Contains(childTicket, ".") {
		return nil, fmt.Errorf("下级控制端版本过旧，不支持经上级打开页面，请升级下级控制端")
	}
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return nil, fmt.Errorf("下级控制端返回的页面地址无效")
	}
	// The child names the host it was asked by, which a port forwarder or
	// proxy in between may have changed. Only its port and path are used.
	var token string
	if value, ok := reply["relay"]; ok {
		if json.Unmarshal(value, &token) != nil || len(token) < 32 || len(token) > 128 || strings.Trim(token, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return nil, fmt.Errorf("下级控制端返回的页面地址无效")
		}
		delete(reply, "relay")
	}
	if token == "" {
		port := target.Port()
		if port == "" {
			return nil, fmt.Errorf("下级控制端返回的页面地址无效")
		}
		target.Host = net.JoinHostPort(state.client.base.Hostname(), port)
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || len(cookie.Value) < 32 {
		return nil, fmt.Errorf("登录会话已失效，请重新登录")
	}
	relay, err := a.childRelayFor(state, target, fullID, kind, token)
	if err != nil {
		return nil, err
	}
	ticket, err := relay.issueTicket(cookie.Value)
	if err != nil {
		return nil, err
	}
	path := target.EscapedPath()
	if path == "" {
		path = "/"
	}
	if target.RawQuery != "" {
		path += "?" + target.RawQuery
	}
	local, err := a.consoleURL(r, relay.port, path)
	if err != nil {
		return nil, err
	}
	reply["url"], _ = json.Marshal(local)
	reply["ticket"], _ = json.Marshal(childTicket + "." + ticket)
	if r.Header.Get(consoleRelayAsk) == "1" {
		reply["relay"], _ = json.Marshal(relay.relayToken)
	}
	return json.Marshal(reply)
}

// childRelayByToken finds the relay a Server above reaches through this
// Server's web address.
func (a *apiServer) childRelayByToken(token string) *childRelay {
	if a.children == nil {
		return nil
	}
	a.children.mu.Lock()
	relays := a.children.relays
	a.children.mu.Unlock()
	if relays == nil {
		return nil
	}
	relays.mu.Lock()
	defer relays.mu.Unlock()
	for _, item := range relays.items {
		if subtle.ConstantTimeCompare([]byte(item.relayToken), []byte(token)) == 1 {
			return item
		}
	}
	return nil
}

// writeChildConsoleResponse buffers a small console reply and rewrites its
// URL and ticket before answering.
func (a *apiServer) writeChildConsoleResponse(w http.ResponseWriter, r *http.Request, state *childState, fullID, kind string, resp *childResponse) {
	if resp.StatusCode >= 300 {
		writeChildResponse(w, state, resp)
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if err != nil {
		writeChildError(w, state, err)
		return
	}
	rewritten, err := a.relayConsoleURL(r, state, fullID, kind, data)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeChildResponse(w, state, &childResponse{StatusCode: resp.StatusCode, Header: resp.Header, Body: io.NopCloser(bytes.NewReader(rewritten))})
}
