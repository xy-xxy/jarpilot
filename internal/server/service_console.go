package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/agent"
	"jarpilot/internal/proto"
)

type handlerWithConsoles struct {
	http.Handler
	consoles *consolePortals
}

type consolePortal struct {
	server *http.Server
	listen net.Listener
	port   int
}

type consolePortals struct {
	mu     sync.Mutex
	api    *apiServer
	items  map[string]*consolePortal
	closed bool
}

func newConsolePortals(a *apiServer) *consolePortals {
	return &consolePortals{api: a, items: make(map[string]*consolePortal)}
}

func (p *consolePortals) Close() {
	p.mu.Lock()
	p.closed = true
	for _, item := range p.items {
		_ = item.server.Close()
	}
	p.items = nil
	p.mu.Unlock()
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
		Spec   agent.ServiceSpec `json:"spec"`
		Status agent.Status      `json:"status"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if result.Spec.Kind != "nacos" && result.Spec.Kind != "minio" && result.Spec.Kind != "rustfs" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("该服务没有原生 Web 控制台"))
		return
	}
	if result.Status.State != agent.StateRunning {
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
	writeJSON(w, http.StatusOK, map[string]string{"url": consoleURL})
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
	if a.cfg.TLSCertFile != "" || secureBrowserCookie(r, a.cfg.TrustedProxies) {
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
	writeJSON(w, http.StatusOK, map[string]string{"url": consoleURL})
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
	if p.api.cfg.TLSCertFile != "" {
		if _, err := tls.LoadX509KeyPair(p.api.cfg.TLSCertFile, p.api.cfg.TLSKeyFile); err != nil {
			_ = listener.Close()
			return 0, fmt.Errorf("控制台 TLS 证书无效: %w", err)
		}
	}
	proxy := p.proxy(nodeID, service)
	srv := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	p.items[key] = &consolePortal{server: srv, listen: listener, port: port}
	go func() {
		var serveErr error
		if p.api.cfg.TLSCertFile != "" {
			serveErr = srv.ServeTLS(listener, p.api.cfg.TLSCertFile, p.api.cfg.TLSKeyFile)
		} else {
			serveErr = srv.Serve(listener)
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			log.Printf("中间件控制台 %s/%s 端口 %d 退出: %v", nodeID, service, port, serveErr)
		}
	}()
	return port, nil
}

func (p *consolePortals) proxy(nodeID, service string) http.Handler {
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return newServiceConsoleConn(p.api.hub, nodeID, service)
		},
	}
	target := &url.URL{Scheme: "http", Host: "agent.invalid"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		log.Printf("中间件控制台 %s/%s 转发失败: %v", nodeID, service, err)
		http.Error(w, "中间件控制台暂不可用", http.StatusBadGateway)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		principal, ok := p.api.sessions.lookup(r, p.api.accounts)
		allowed := canAddService(principal.Role)
		if service == "@crest" {
			allowed = canManageProxy(principal.Role)
		}
		if !ok || !allowed || !p.api.canViewNode(principal, nodeID) {
			http.Error(w, "请先登录 JarPilot 并使用有权限的账号", http.StatusUnauthorized)
			return
		}
		if !safeMethod(r.Method) || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			if !requestOriginAllowed(r, nil) {
				http.Error(w, "拒绝跨站请求", http.StatusForbidden)
				return
			}
		}
		// Never forward JarPilot's own session cookie or CSRF token to middleware.
		cookies := r.Cookies()
		r.Header.Del("Cookie")
		for _, cookie := range cookies {
			if cookie.Name != sessionCookieName {
				r.AddCookie(cookie)
			}
		}
		r.Header.Del("X-JarPilot-CSRF")
		r.Header.Del("X-JarPilot-Token")
		r.Header.Del("X-Forwarded-For")
		r.Header.Del("X-Forwarded-Host")
		r.Header.Del("X-Forwarded-Proto")
		r.Header.Del("Forwarded")
		proxy.ServeHTTP(w, r)
	})
}
