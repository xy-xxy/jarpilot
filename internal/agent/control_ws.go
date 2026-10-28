package agent

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"jarpilot/internal/proto"
)

func (c *Connector) prepareControlWSListener(addr string) (net.Listener, error) {
	if c.cfg.Token == "" {
		return nil, fmt.Errorf("WebSocket 控制监听必须配置非空 token")
	}
	tlsCfg, err := c.controlTLSConfig()
	if err != nil {
		return nil, fmt.Errorf("WebSocket 控制监听 TLS 配置无效: %w", err)
	}
	if externallyBound(addr) {
		if tlsCfg == nil {
			log.Printf("安全警告：WebSocket 控制监听 %s 未启用 TLS；请仅用于可信内网或置于 HTTPS 代理后", addr)
		}
		if len(c.cfg.ControlAllow) == 0 {
			log.Printf("WebSocket 控制监听未配置来源白名单，将依赖 Token 随机挑战认证")
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("WebSocket 控制监听启动失败 %s: %w", addr, err)
	}
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	return ln, nil
}

func (c *Connector) ServeControlWSListener(ln net.Listener, stop <-chan struct{}) {
	path := c.cfg.ControlWSPath + "/ws/control"
	upgrader := websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096, CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if !ipAllowed(c.cfg.ControlAllow, r.RemoteAddr) {
			http.Error(w, "control source denied", http.StatusForbidden)
			return
		}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(proto.MaxMessageSize + 4096)
		go c.serveControlConn(proto.NewWSStreamConn(ws))
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 1 << 20}
	log.Printf("WebSocket 控制监听已启动: %s%s", ln.Addr(), path)
	go func() { <-stop; _ = ln.Close(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed && !errors.Is(err, net.ErrClosed) {
		log.Printf("WebSocket 控制监听异常退出: %v", err)
	}
}
