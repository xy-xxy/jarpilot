package server

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"sort"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

// Dialer 正向连接管理：控制端按 IP 主动拨号连 agent（裸 TCP + 换行 JSON），
// 用于 agent 无法回连控制端、但控制端能访问 agent IP 的场景。断线自动重连。
type Dialer struct {
	hub       *Hub
	token     string
	path      string // 持久化文件
	mu        sync.Mutex
	eps       map[string]chan struct{} // endpoint -> stop
	tlsConfig *tls.Config
}

func NewDialer(hub *Hub, token, path string, initial []string, tlsConfigs ...*tls.Config) *Dialer {
	d := &Dialer{hub: hub, token: token, path: path, eps: map[string]chan struct{}{}}
	if len(tlsConfigs) > 0 && tlsConfigs[0] != nil {
		d.tlsConfig = tlsConfigs[0].Clone()
	}
	saved := d.loadFile()
	set := map[string]bool{}
	for _, e := range append(initial, saved...) {
		if e = normalizeEndpoint(e); e != "" {
			set[e] = true
		}
	}
	for e := range set {
		d.start(e)
	}
	return d
}

func normalizeEndpoint(e string) string {
	e = trimSpace(e)
	if e == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(e); err != nil {
		return "" // 必须是 host:port
	}
	return e
}

func trimSpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func (d *Dialer) List() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.eps))
	for e := range d.eps {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

func (d *Dialer) Add(ep string) error {
	ep = normalizeEndpoint(ep)
	if ep == "" {
		return fmt.Errorf("地址格式应为 IP:端口，如 192.168.1.50:7720")
	}
	d.mu.Lock()
	if _, ok := d.eps[ep]; ok {
		d.mu.Unlock()
		return nil
	}
	d.start(ep)
	d.saveLocked()
	d.mu.Unlock()
	return nil
}

func (d *Dialer) Remove(ep string) error {
	ep = normalizeEndpoint(ep)
	d.mu.Lock()
	defer d.mu.Unlock()
	stop, ok := d.eps[ep]
	if !ok {
		return fmt.Errorf("拨号地址 %q 不存在", ep)
	}
	close(stop)
	delete(d.eps, ep)
	d.saveLocked()
	return nil
}

// start 需持有 d.mu（Add）或初始化时调用
func (d *Dialer) start(ep string) {
	stop := make(chan struct{})
	d.eps[ep] = stop
	go d.dialLoop(ep, stop)
}

func (d *Dialer) dialLoop(ep string, stop chan struct{}) {
	delay := 3 * time.Second
	for {
		select {
		case <-stop:
			return
		default:
		}
		if err := d.dialOnce(ep, stop); err != nil {
			log.Printf("拨号 %s 失败/断开: %v，%s 后重试", ep, err, delay)
		}
		select {
		case <-stop:
			return
		case <-time.After(delay):
		}
		if delay < 30*time.Second {
			delay *= 2
		}
	}
}

func (d *Dialer) dialOnce(ep string, stop chan struct{}) error {
	if d.token == "" {
		return fmt.Errorf("正向连接必须配置非空 token")
	}
	var conn net.Conn
	var err error
	if d.tlsConfig != nil {
		conn, err = tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", ep, d.tlsConfig)
	} else {
		conn, err = net.DialTimeout("tcp", ep, 10*time.Second)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
	// 握手：先发 token 行
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte(d.token + "\n")); err != nil {
		return err
	}
	r := bufio.NewReaderSize(conn, 4096)
	// 读 register
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	line, err := proto.ReadLine(r, proto.MaxMessageSize)
	if err != nil {
		return err
	}
	var reg proto.Message
	if json.Unmarshal(line, &reg) != nil || reg.Type != proto.TypeRegister || reg.Node == nil || reg.Node.ID == "" {
		return fmt.Errorf("对端注册消息无效")
	}
	node := *reg.Node

	var wmu sync.Mutex
	localHost, _, err := net.SplitHostPort(conn.LocalAddr().String())
	if err != nil {
		return err
	}
	ac := &agentConn{
		localHost: localHost,
		pending:   map[string]chan *proto.Message{},
		writeFn: func(m *proto.Message) error {
			b, err := json.Marshal(m)
			if err != nil {
				return err
			}
			wmu.Lock()
			defer wmu.Unlock()
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			_, e := conn.Write(append(b, '\n'))
			return e
		},
		closeFn: func() { conn.Close() },
	}
	rip := ep
	if host, _, e := net.SplitHostPort(ep); e == nil {
		rip = host
	}
	cleanup := d.hub.registerConn(node, ac, rip)
	defer cleanup()

	// stop（被移除/关服）触发时主动断开，唤醒下面的读循环
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop:
			conn.Close()
		case <-done:
		}
	}()

	d.hub.dispatchLoop(node.ID, ac, func() (*proto.Message, error) {
		_ = conn.SetReadDeadline(time.Now().Add(serverReadTimeout))
		l, err := proto.ReadLine(r, proto.MaxMessageSize)
		if err != nil {
			return nil, err
		}
		if len(l) <= 1 {
			return &proto.Message{}, nil
		}
		var m proto.Message
		if json.Unmarshal(l, &m) != nil {
			return &proto.Message{}, nil
		}
		return &m, nil
	})
	return nil
}

// dialTLSConfig validates the CA before any connection is started; TLS errors
// never fall back to plaintext or skip certificate/hostname verification.
func dialTLSConfig(cfg *Config) (*tls.Config, error) {
	if !cfg.DialTLS {
		if cfg.DialTLSCAFile != "" {
			return nil, fmt.Errorf("dial_tls_ca_file 需要同时启用 dial_tls")
		}
		return nil, nil
	}
	out := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.DialTLSCAFile == "" {
		return out, nil
	}
	pem, err := os.ReadFile(cfg.DialTLSCAFile)
	if err != nil {
		return nil, err
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("dial_tls_ca_file 中没有有效证书")
	}
	out.RootCAs = pool
	return out, nil
}

func (d *Dialer) loadFile() []string {
	data, err := os.ReadFile(d.path)
	if err != nil {
		return nil
	}
	var list []string
	_ = json.Unmarshal(data, &list)
	return list
}

func (d *Dialer) saveLocked() {
	list := make([]string, 0, len(d.eps))
	for e := range d.eps {
		list = append(list, e)
	}
	sort.Strings(list)
	data, _ := json.MarshalIndent(list, "", "  ")
	_ = os.WriteFile(d.path, data, 0o644)
}
