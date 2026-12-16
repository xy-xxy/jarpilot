package server

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"jarpilot/internal/proto"
)

// Dialer 正向连接管理：控制端按 IP 主动拨号连 agent（裸 TCP + 换行 JSON），
// 用于 agent 无法回连控制端、但控制端能访问 agent IP 的场景。断线自动重连。
type Dialer struct {
	hub           *Hub
	token         string
	path          string // 持久化文件
	mu            sync.Mutex
	eps           map[string]chan struct{} // endpoint -> stop
	rebootAllowed map[string]bool
	tlsCerts      map[string]string // endpoint -> pinned Agent certificate PEM
	tlsConfig     *tls.Config
	defaultTLS    bool
}

func NewDialer(hub *Hub, token, path string, initial []string, tlsConfigs ...*tls.Config) *Dialer {
	if len(tlsConfigs) > 0 {
		return newDialer(hub, token, path, initial, tlsConfigs[0], tlsConfigs[0] != nil)
	}
	return newDialer(hub, token, path, initial, nil, false)
}

func newDialer(hub *Hub, token, path string, initial []string, tlsConfig *tls.Config, defaultTLS bool) *Dialer {
	d := &Dialer{hub: hub, token: token, path: path, eps: map[string]chan struct{}{}, rebootAllowed: map[string]bool{}, tlsCerts: map[string]string{}, defaultTLS: defaultTLS}
	if tlsConfig != nil {
		d.tlsConfig = tlsConfig.Clone()
	}
	saved := d.loadFile()
	set := map[string]bool{}
	for _, e := range append(initial, saved...) {
		if e = normalizeDialEndpoint(e); e != "" {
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
	_, port, err := net.SplitHostPort(e)
	if err != nil {
		return "" // 必须是 host:port
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return ""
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

func (d *Dialer) RebootAllowed() map[string]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]bool, len(d.rebootAllowed))
	for ep, allowed := range d.rebootAllowed {
		if allowed {
			out[ep] = true
		}
	}
	return out
}

func (d *Dialer) TLSCertificates() map[string]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]bool, len(d.tlsCerts))
	for ep, cert := range d.tlsCerts {
		if cert != "" {
			out[ep] = true
		}
	}
	return out
}

func (d *Dialer) AllowsReboot(ep string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, exists := d.eps[ep]
	return exists && d.rebootAllowed[ep]
}

func (d *Dialer) SetRebootAllowed(ep string, allowed bool) error {
	ep = normalizeDialEndpoint(ep)
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.eps[ep]; !exists {
		return fmt.Errorf("拨号地址 %q 不存在", ep)
	}
	previous := d.rebootAllowed[ep]
	if allowed {
		d.rebootAllowed[ep] = true
	} else {
		delete(d.rebootAllowed, ep)
	}
	if err := d.saveLocked(); err != nil {
		if previous {
			d.rebootAllowed[ep] = true
		} else {
			delete(d.rebootAllowed, ep)
		}
		return err
	}
	return nil
}

func (d *Dialer) Add(ep string) error {
	ep = normalizeDialEndpoint(ep)
	if ep == "" {
		return fmt.Errorf("地址格式应为 IP:端口 或 tls://IP:端口，如 tls://192.168.1.50:7720")
	}
	d.mu.Lock()
	if _, ok := d.eps[ep]; ok {
		d.mu.Unlock()
		return nil
	}
	stop := make(chan struct{})
	d.eps[ep] = stop
	if err := d.saveLocked(); err != nil {
		delete(d.eps, ep)
		d.mu.Unlock()
		return err
	}
	go d.dialLoop(ep, stop)
	d.mu.Unlock()
	return nil
}

// AddWithCertificate pins an Agent's certificate to one dial address. An
// existing address is reconnected immediately so the new certificate is used.
func (d *Dialer) AddWithCertificate(ep string, cert []byte) error {
	ep = normalizeDialEndpoint(ep)
	if ep == "" {
		return fmt.Errorf("拨号地址无效")
	}
	if !d.endpointUsesTLS(ep) {
		return fmt.Errorf("上传证书需要先启用该地址的 TLS")
	}
	pemCert, _, err := validateEndpointCertificate(ep, cert)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tlsCerts == nil {
		d.tlsCerts = make(map[string]string)
	}
	previous, hadCert := d.tlsCerts[ep]
	stop, existed := d.eps[ep]
	d.tlsCerts[ep] = pemCert
	if !existed {
		stop = make(chan struct{})
		d.eps[ep] = stop
	}
	if err := d.saveLocked(); err != nil {
		if hadCert {
			d.tlsCerts[ep] = previous
		} else {
			delete(d.tlsCerts, ep)
		}
		if !existed {
			delete(d.eps, ep)
		}
		return err
	}
	if existed {
		close(stop)
		stop = make(chan struct{})
		d.eps[ep] = stop
	}
	go d.dialLoop(ep, stop)
	return nil
}

func (d *Dialer) Remove(ep string) error {
	ep = normalizeDialEndpoint(ep)
	d.mu.Lock()
	defer d.mu.Unlock()
	stop, ok := d.eps[ep]
	if !ok {
		return fmt.Errorf("拨号地址 %q 不存在", ep)
	}
	delete(d.eps, ep)
	previous := d.rebootAllowed[ep]
	previousCert, hadCert := d.tlsCerts[ep]
	delete(d.rebootAllowed, ep)
	delete(d.tlsCerts, ep)
	if err := d.saveLocked(); err != nil {
		d.eps[ep] = stop
		if previous {
			d.rebootAllowed[ep] = true
		}
		if hadCert {
			d.tlsCerts[ep] = previousCert
		}
		return err
	}
	close(stop)
	return nil
}

// Reconnect drops the current session and starts a fresh dial attempt without
// changing the saved address, TLS certificate, or reboot permission.
func (d *Dialer) Reconnect(ep string) error {
	ep = normalizeDialEndpoint(ep)
	d.mu.Lock()
	defer d.mu.Unlock()
	stop, ok := d.eps[ep]
	if !ok {
		return fmt.Errorf("拨号地址 %q 不存在", ep)
	}
	close(stop)
	next := make(chan struct{})
	d.eps[ep] = next
	go d.dialLoop(ep, next)
	return nil
}

// SwitchLegacy explicitly changes one saved endpoint between the old raw-Token
// handshake and the current HMAC handshake. It never falls back automatically.
func (d *Dialer) SwitchLegacy(ep string) (string, error) {
	ep = normalizeDialEndpoint(ep)
	if ep == "" {
		return "", fmt.Errorf("拨号地址无效")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	stop, ok := d.eps[ep]
	if !ok {
		return "", fmt.Errorf("拨号地址 %q 不存在", ep)
	}
	target, old := splitLegacyEndpoint(ep)
	webTarget, _ := splitTLSEndpoint(target)
	if relay, ok := parseRelayEndpoint(target); ok {
		webTarget = relay.target
	}
	if _, _, web := controlWebTarget(webTarget, false); web {
		return "", fmt.Errorf("WebSocket 控制地址仅支持 HMAC 握手，无需切换旧协议")
	}
	next := "legacy://" + target
	if old {
		next = target
	}
	if _, exists := d.eps[next]; exists {
		return "", fmt.Errorf("目标拨号地址已存在")
	}
	delete(d.eps, ep)
	allowed := d.rebootAllowed[ep]
	cert, hadCert := d.tlsCerts[ep]
	delete(d.rebootAllowed, ep)
	delete(d.tlsCerts, ep)
	nextStop := make(chan struct{})
	d.eps[next] = nextStop
	if allowed {
		d.rebootAllowed[next] = true
	}
	if hadCert {
		d.tlsCerts[next] = cert
	}
	if err := d.saveLocked(); err != nil {
		delete(d.eps, next)
		delete(d.rebootAllowed, next)
		delete(d.tlsCerts, next)
		d.eps[ep] = stop
		if allowed {
			d.rebootAllowed[ep] = true
		}
		if hadCert {
			d.tlsCerts[ep] = cert
		}
		return "", err
	}
	close(stop)
	go d.dialLoop(next, nextStop)
	return next, nil
}

// endpointUsesTLS reports whether dialOnce will encrypt this address: the
// global dial_tls switch, a tls:// prefix, or an explicit wss:// target.
func (d *Dialer) endpointUsesTLS(ep string) bool {
	plain, _ := splitLegacyEndpoint(ep)
	plain, explicitTLS := splitTLSEndpoint(plain)
	if d.defaultTLS || explicitTLS {
		return true
	}
	target := plain
	if relay, ok := parseRelayEndpoint(plain); ok {
		target = relay.target
	}
	webURL, _, _ := controlWebTarget(target, false)
	return strings.HasPrefix(webURL, "wss://")
}

var (
	errDialEndpointMissing = errors.New("拨号地址不存在")
	errDialEndpointExists  = errors.New("目标拨号地址已存在")
)

// pinnedCertificateOutOfDate reports a stored CRT whose validity period does
// not cover now, so that Edit can say so instead of blaming the new address.
func pinnedCertificateOutOfDate(pemCert string) bool {
	block, _ := pem.Decode([]byte(pemCert))
	if block == nil {
		return false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}
	now := time.Now()
	return now.Before(cert.NotBefore) || now.After(cert.NotAfter)
}

// dialCertChange says what an edit did with the Agent CRT pinned to the address.
type dialCertChange int

const (
	dialCertUnpinned dialCertChange = iota // none before, none after
	dialCertKept                           // the pinned CRT moved with the address
	dialCertUploaded                       // a new CRT was pinned
	dialCertCleared                        // the pinned CRT was dropped
)

// dialEditResult is what Edit saved: the address as stored and what became of
// its pinned CRT. Both are decided under the lock that saves the change, so
// that they describe this edit and no other change made at the same moment.
type dialEditResult struct {
	Endpoint string
	Cert     dialCertChange
}

// Edit changes one saved dial address in place: the address itself, whether
// it uses TLS, and its pinned Agent certificate. The reboot permission moves
// with it. A new CRT replaces the pinned one; without one the pinned CRT is
// kept when it still matches the new target and the address still uses TLS,
// and dropped when clearCert is set or TLS is turned off. Nothing changes,
// and the running connection is left alone, unless the change is saved.
func (d *Dialer) Edit(oldEp, newEp string, cert []byte, clearCert bool) (dialEditResult, error) {
	oldEp = normalizeDialEndpoint(oldEp)
	newEp = normalizeDialEndpoint(newEp)
	d.mu.Lock()
	defer d.mu.Unlock()
	stop, ok := d.eps[oldEp]
	if !ok || oldEp == "" {
		return dialEditResult{}, fmt.Errorf("%w：%s", errDialEndpointMissing, oldEp)
	}
	if newEp == "" {
		return dialEditResult{}, fmt.Errorf("地址格式应为 IP:端口[/路径]、tls://IP:端口 或 via://跳板ID/目标IP:端口[/路径]")
	}
	if newEp != oldEp {
		if _, exists := d.eps[newEp]; exists {
			return dialEditResult{}, errDialEndpointExists
		}
	}
	allowed := d.rebootAllowed[oldEp]
	oldCert, hadCert := d.tlsCerts[oldEp]
	useTLS := d.endpointUsesTLS(newEp)
	pinned, change := "", dialCertUnpinned
	switch {
	case len(cert) > 0:
		if !useTLS {
			return dialEditResult{}, fmt.Errorf("上传证书需要先启用该地址的 TLS")
		}
		pemCert, _, err := validateEndpointCertificate(newEp, cert)
		if err != nil {
			return dialEditResult{}, err
		}
		pinned, change = pemCert, dialCertUploaded
	case !useTLS || clearCert:
		// The new address keeps no pinned CRT.
		if oldCert != "" {
			change = dialCertCleared
		}
	case oldCert != "":
		if _, _, err := validateEndpointCertificate(newEp, []byte(oldCert)); err != nil {
			if pinnedCertificateOutOfDate(oldCert) {
				return dialEditResult{}, fmt.Errorf("原 CRT 证书已过期或尚未生效，请上传新 CRT 证书或清除原证书")
			}
			return dialEditResult{}, fmt.Errorf("原 CRT 证书与新目标地址不匹配，请上传新 CRT 证书或清除原证书")
		}
		pinned, change = oldCert, dialCertKept
	}
	if d.rebootAllowed == nil {
		d.rebootAllowed = make(map[string]bool)
	}
	if d.tlsCerts == nil {
		d.tlsCerts = make(map[string]string)
	}
	delete(d.eps, oldEp)
	delete(d.rebootAllowed, oldEp)
	delete(d.tlsCerts, oldEp)
	nextStop := make(chan struct{})
	d.eps[newEp] = nextStop
	if allowed {
		d.rebootAllowed[newEp] = true
	}
	if pinned != "" {
		d.tlsCerts[newEp] = pinned
	}
	if err := d.saveLocked(); err != nil {
		delete(d.eps, newEp)
		delete(d.rebootAllowed, newEp)
		delete(d.tlsCerts, newEp)
		d.eps[oldEp] = stop
		if allowed {
			d.rebootAllowed[oldEp] = true
		}
		if hadCert {
			d.tlsCerts[oldEp] = oldCert
		}
		return dialEditResult{}, err
	}
	close(stop)
	go d.dialLoop(newEp, nextStop)
	return dialEditResult{Endpoint: newEp, Cert: change}, nil
}

// start 需持有 d.mu（Add）或初始化时调用
func (d *Dialer) start(ep string) {
	stop := make(chan struct{})
	d.eps[ep] = stop
	go d.dialLoop(ep, stop)
}

func (d *Dialer) dialLoop(ep string, stop chan struct{}) {
	delay := 3 * time.Second
	plain, _ := splitLegacyEndpoint(ep)
	plain, _ = splitTLSEndpoint(plain)
	relay, isRelay := parseRelayEndpoint(plain)
	for {
		select {
		case <-stop:
			return
		default:
		}
		var change <-chan struct{}
		if isRelay && relay.via != "" {
			if !d.waitRelayOnline(relay.via, stop) {
				return
			}
			select {
			case <-stop:
				return
			default:
			}
			_, change = d.hub.nodeConnectionState(relay.via)
		}
		if err := d.dialOnce(ep, stop); err != nil {
			if !isRelay || relay.via == "" {
				log.Printf("拨号 %s 失败/断开: %v，%s 后重试", ep, err, delay)
			} else {
				if online, _ := d.hub.nodeConnectionState(relay.via); online {
					log.Printf("拨号 %s 失败/断开: %v，%s 后重试", ep, err, delay)
				} else {
					log.Printf("拨号 %s 失败/断开: %v；等待跳板节点 %s 上线", ep, err, relay.via)
				}
			}
		}
		if isRelay && relay.via != "" {
			online, _ := d.hub.nodeConnectionState(relay.via)
			if !online {
				delay = 3 * time.Second
				continue
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-change:
			timer.Stop()
			delay = 3 * time.Second
			continue
		case <-timer.C:
		}
		if delay < 30*time.Second {
			delay *= 2
		}
	}
}

func (d *Dialer) waitRelayOnline(via string, stop <-chan struct{}) bool {
	waiting := false
	for {
		select {
		case <-stop:
			return false
		default:
		}
		online, event := d.hub.nodeConnectionState(via)
		if online {
			return true
		}
		if !waiting {
			log.Printf("跳板节点 %s 离线，等待上线后拨号下级机器", via)
			waiting = true
		}
		select {
		case <-stop:
			return false
		case <-event:
		}
	}
}

func (d *Dialer) dialOnce(ep string, stop chan struct{}) error {
	configuredEndpoint := ep
	ep, legacy := splitLegacyEndpoint(ep)
	ep, explicitTLS := splitTLSEndpoint(ep)
	relay, isRelay := parseRelayEndpoint(ep)
	target := ep
	if isRelay {
		target = relay.target
	}
	webURL, webAddress, web := controlWebTarget(target, d.defaultTLS || explicitTLS)
	if strings.Contains(target, "/") && !web {
		return fmt.Errorf("WebSocket 控制地址无效，应为 IP:端口/路径前缀")
	}
	if web && legacy {
		return fmt.Errorf("路径型 WebSocket 控制连接不支持旧版明文 Token 握手")
	}
	useTLS := d.defaultTLS || explicitTLS || strings.HasPrefix(webURL, "wss://")
	var tlsCfg *tls.Config
	if useTLS {
		var configErr error
		tlsCfg, configErr = d.endpointTLSConfig(configuredEndpoint, web)
		if configErr != nil {
			return configErr
		}
	}
	if legacy && d.token == "" {
		return fmt.Errorf("旧协议拨号必须配置非空 token")
	}
	var conn net.Conn
	var err error
	if web {
		wsDialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, TLSClientConfig: tlsCfg}
		if isRelay {
			if relay.via == "" {
				return fmt.Errorf("跳板地址缺少 Agent 节点 ID")
			}
			wsDialer.NetDialContext = func(_ context.Context, _, _ string) (net.Conn, error) {
				return newRelayTunnelConn(d.hub, relay.via, webAddress)
			}
		}
		var ws *websocket.Conn
		ws, _, err = wsDialer.Dial(webURL, nil)
		if err == nil {
			conn = proto.NewWSStreamConn(ws)
		}
	} else if isRelay {
		if relay.via == "" || relay.target == "" {
			return fmt.Errorf("跳板地址格式应为 via://Agent节点ID/目标IP:端口")
		}
		conn, err = newRelayTunnelConn(d.hub, relay.via, relay.target)
		if err == nil && useTLS {
			cfg, configErr := relayTLSConfig(tlsCfg, relay.target)
			if configErr != nil {
				_ = conn.Close()
				return configErr
			}
			tlsConn := tls.Client(conn, cfg)
			if handshakeErr := tlsConn.Handshake(); handshakeErr != nil {
				_ = conn.Close()
				return handshakeErr
			}
			conn = tlsConn
		}
	} else if useTLS {
		conn, err = tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", ep, tlsCfg)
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
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var r *bufio.Reader
	var controlKey [32]byte
	if legacy {
		if _, err := conn.Write([]byte(d.token + "\n")); err != nil {
			return err
		}
		r = bufio.NewReaderSize(conn, 4096)
	} else {
		r, controlKey, err = proto.TCPClientAuthWithKey(conn, d.token)
		if err != nil {
			return err
		}
	}
	_ = conn.SetDeadline(time.Time{})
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
	if node.EncryptedControl && !legacy {
		ack, _ := json.Marshal(proto.Message{Type: proto.TypeSecureAck, Proof: proto.SecureAckMAC(controlKey)})
		if _, err := conn.Write(append(ack, '\n')); err != nil {
			return err
		}
		conn = proto.NewSecureConn(proto.NewBufferedConn(conn, r), controlKey, true)
		r = bufio.NewReaderSize(conn, 4096)
	}

	var wmu sync.Mutex
	localHost, _, err := net.SplitHostPort(conn.LocalAddr().String())
	if err != nil {
		return err
	}
	ac := &agentConn{
		dialEndpoint: configuredEndpoint,
		localHost:    localHost,
		pending:      map[string]chan *proto.Message{},
		writeFn: func(m *proto.Message) error {
			b, err := json.Marshal(m)
			if err != nil {
				return err
			}
			wmu.Lock()
			defer wmu.Unlock()
			_ = conn.SetWriteDeadline(time.Now().Add(controlWriteTimeout(m)))
			_, e := conn.Write(append(b, '\n'))
			return e
		},
		closeFn: func() { conn.Close() },
	}
	rip := ep
	if isRelay {
		rip = relay.target
	}
	if web {
		rip = webAddress
	}
	if host, _, e := net.SplitHostPort(rip); e == nil {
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

func (d *Dialer) endpointTLSConfig(ep string, allowSystemRoots ...bool) (*tls.Config, error) {
	d.mu.Lock()
	cert := d.tlsCerts[ep]
	base := d.tlsConfig
	d.mu.Unlock()
	if base == nil && cert == "" && !(len(allowSystemRoots) > 0 && allowSystemRoots[0]) {
		return nil, fmt.Errorf("正向 TLS 配置不可用")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if base != nil {
		cfg = base.Clone()
	}
	if cert != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(cert)) {
			return nil, fmt.Errorf("拨号地址 %s 的证书无效，请重新上传", ep)
		}
		block, _ := pem.Decode([]byte(cert))
		if block == nil {
			return nil, fmt.Errorf("拨号地址 %s 的证书无效，请重新上传", ep)
		}
		previousVerify := cfg.VerifyConnection
		cfg.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || subtle.ConstantTimeCompare(state.PeerCertificates[0].Raw, block.Bytes) != 1 {
				return fmt.Errorf("拨号地址 %s 的 Agent 证书已变化，请上传新 CRT", ep)
			}
			if previousVerify != nil {
				return previousVerify(state)
			}
			return nil
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

// A relay tunnel has no TCP dial target for tls.Client to infer the peer name
// from. Use the final Agent address, never the jump Agent's address.
func relayTLSConfig(base *tls.Config, target string) (*tls.Config, error) {
	host, _, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return nil, fmt.Errorf("跳板目标地址 %q 无效", target)
	}
	cfg := base.Clone()
	cfg.ServerName = host
	return cfg, nil
}

// dialTLSConfig validates the CA before any connection is started; TLS errors
// never fall back to plaintext or skip certificate/hostname verification.
func dialTLSConfig(cfg *Config) (*tls.Config, error) {
	out := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.DialTLSCAFile == "" {
		return out, nil
	}
	pem, err := os.ReadFile(cfg.DialTLSCAFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("dial_tls_ca_file 中没有有效证书")
	}
	out.RootCAs = pool
	return out, nil
}

type dialRecord struct {
	Endpoint    string `json:"endpoint"`
	AllowReboot bool   `json:"allow_reboot,omitempty"`
	TLSCert     string `json:"tls_cert,omitempty"`
}

func (d *Dialer) loadFile() []string {
	data, err := os.ReadFile(d.path)
	if err != nil {
		return nil
	}
	var records []dialRecord
	if json.Unmarshal(data, &records) == nil {
		list := make([]string, 0, len(records))
		for _, record := range records {
			if ep := normalizeDialEndpoint(record.Endpoint); ep != "" {
				list = append(list, ep)
				if record.AllowReboot {
					d.rebootAllowed[ep] = true
				}
				if record.TLSCert != "" {
					d.tlsCerts[ep] = record.TLSCert
				}
			}
		}
		return list
	}
	var list []string
	_ = json.Unmarshal(data, &list)
	return list
}

func (d *Dialer) saveLocked() error {
	list := make([]dialRecord, 0, len(d.eps))
	for e := range d.eps {
		list = append(list, dialRecord{Endpoint: e, AllowReboot: d.rebootAllowed[e], TLSCert: d.tlsCerts[e]})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Endpoint < list[j].Endpoint })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(d.path), ".dial-agents-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), d.path)
}
