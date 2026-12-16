package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

const relayIdleTimeout = 5 * time.Minute
const maxRelayConnections = 256
const relayMaxWaitMS = 20000

const (
	relayWriteTurn = iota
	relayReadTurn
)

// relayOrder serializes sequenced reads and writes of one relay. Sequence
// numbers start at 1 independently for each direction.
type relayOrder struct {
	mu      sync.Mutex
	next    [2]uint64
	waiting [2]int // requests queued behind the current turn
	changed chan struct{}
	closed  bool
}

// How long a sequenced request waits for its predecessors (vars for tests).
var (
	relayReadTurnTimeout  = time.Duration(relayMaxWaitMS)*time.Millisecond + 40*time.Second
	relayWriteTurnTimeout = 2 * time.Minute
)

// relayPollSlice is how often a long-poll read checks whether a later read is
// already queued, in which case it returns early and lets the last one wait.
const relayPollSlice = 50 * time.Millisecond

func newRelayOrder() *relayOrder {
	return &relayOrder{next: [2]uint64{1, 1}, changed: make(chan struct{})}
}

func (o *relayOrder) wait(kind int, seq uint64, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	o.mu.Lock()
	o.waiting[kind]++
	defer func() { o.mu.Lock(); o.waiting[kind]--; o.mu.Unlock() }()
	for {
		switch {
		case o.closed:
			o.mu.Unlock()
			return fmt.Errorf("relay 不存在或已关闭")
		case seq == o.next[kind]:
			o.mu.Unlock()
			return nil
		case seq < o.next[kind]:
			o.mu.Unlock()
			return fmt.Errorf("relay 请求序号重复")
		}
		changed := o.changed
		o.mu.Unlock()
		select {
		case <-changed:
		case <-timer.C:
			return fmt.Errorf("等待 relay 前序请求超时")
		}
		o.mu.Lock()
	}
}

// queued reports whether another request of this kind is waiting for its turn.
func (o *relayOrder) queued(kind int) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.waiting[kind] > 0
}

func (o *relayOrder) done(kind int) {
	o.mu.Lock()
	o.next[kind]++
	close(o.changed)
	o.changed = make(chan struct{})
	o.mu.Unlock()
}

func (o *relayOrder) close() {
	o.mu.Lock()
	if !o.closed {
		o.closed = true
		close(o.changed)
		o.changed = make(chan struct{})
	}
	o.mu.Unlock()
}

func (c *Connector) relayOrderFor(id string) *relayOrder {
	c.relayMu.Lock()
	defer c.relayMu.Unlock()
	if c.relays[id] == nil {
		return nil
	}
	if c.relayOrders == nil {
		c.relayOrders = make(map[string]*relayOrder)
	}
	order := c.relayOrders[id]
	if order == nil {
		order = newRelayOrder()
		c.relayOrders[id] = order
	}
	return order
}

func (c *Connector) handleRelay(action string, raw json.RawMessage) (json.RawMessage, error) {
	var p proto.RelayPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" || len(p.ID) > 128 {
		return nil, fmt.Errorf("relay id 无效")
	}
	switch action {
	case proto.ActionRelayOpen:
		if strings.HasPrefix(p.Service, "@db:") {
			if p.Address != "" {
				return nil, fmt.Errorf("数据库代理不能指定任意地址")
			}
			name := strings.TrimPrefix(p.Service, "@db:")
			configured, ok := c.dbmgr.get(name)
			if !ok || !validDBType(configured.Type) {
				return nil, fmt.Errorf("数据库连接 %q 不存在或无效", name)
			}
			if configured.Type == "sqlite" {
				return nil, fmt.Errorf("SQLite 是本机文件数据库，不支持开启网络端口代理")
			}
			if configured.Host == "" || configured.Port < 1 || configured.Port > 65535 {
				return nil, fmt.Errorf("数据库连接 %q 不存在或无效", name)
			}
			p.Address = net.JoinHostPort(configured.Host, strconv.Itoa(configured.Port))
		} else if strings.HasPrefix(p.Service, "@web:") {
			if p.Address != "" {
				return nil, fmt.Errorf("网页代理不能指定额外地址")
			}
			address := strings.TrimPrefix(p.Service, "@web:")
			if err := validateMachineWebTarget(address); err != nil {
				return nil, err
			}
			p.Address = address
		} else if p.Service != "" {
			if p.Address != "" {
				return nil, fmt.Errorf("服务控制台不能指定任意目标地址")
			}
			var err error
			p.Address, err = c.serviceConsoleAddress(p.Service)
			if err != nil {
				return nil, err
			}
		} else {
			if _, _, err := net.SplitHostPort(p.Address); err != nil {
				return nil, fmt.Errorf("目标地址必须是 host:port")
			}
			if !relayTargetAllowed(c.cfg.RelayAllow, p.Address) {
				return nil, fmt.Errorf("跳板目标未列入 Agent relay_allow 白名单")
			}
		}
		conn, err := net.DialTimeout("tcp", p.Address, 10*time.Second)
		if err != nil {
			return nil, err
		}
		c.relayMu.Lock()
		if c.relays == nil {
			c.relays = make(map[string]net.Conn)
			c.relayTimers = make(map[string]*time.Timer)
		}
		if c.relayTimeouts == nil {
			c.relayTimeouts = make(map[string]time.Duration)
		}
		if len(c.relays) >= maxRelayConnections {
			c.relayMu.Unlock()
			_ = conn.Close()
			return nil, fmt.Errorf("跳板连接数已达上限")
		}
		if _, exists := c.relays[p.ID]; exists {
			c.relayMu.Unlock()
			_ = conn.Close()
			return nil, fmt.Errorf("relay id 已存在")
		}
		c.relays[p.ID] = conn
		idleTimeout := relayIdleTimeout
		if strings.HasPrefix(p.Service, "@db:") || strings.HasPrefix(p.Service, "@web:") {
			idleTimeout = 30 * time.Minute
		}
		c.relayTimeouts[p.ID] = idleTimeout
		c.relayTimers[p.ID] = time.AfterFunc(idleTimeout, func() {
			if stale := c.takeRelay(p.ID); stale != nil {
				_ = stale.Close()
			}
		})
		c.relayMu.Unlock()
		return json.Marshal(map[string]bool{"connected": true})
	case proto.ActionRelayClose:
		conn := c.takeRelay(p.ID)
		if conn != nil {
			_ = conn.Close()
		}
		return json.Marshal(map[string]bool{"closed": true})
	case proto.ActionRelayRead, proto.ActionRelayWrite:
		conn := c.touchRelay(p.ID)
		if conn == nil {
			return nil, fmt.Errorf("relay 不存在或已关闭")
		}
		limit := 64 * 1024
		if action == proto.ActionRelayRead {
			limit = 128 * 1024
		}
		var order *relayOrder
		if p.Seq > 0 {
			// Sequenced requests arrive concurrently; apply them in the
			// controller's order so the TCP stream stays intact.
			kind, timeout := relayWriteTurn, relayWriteTurnTimeout
			if action == proto.ActionRelayRead {
				kind, timeout = relayReadTurn, relayReadTurnTimeout
			}
			order = c.relayOrderFor(p.ID)
			if order == nil {
				return nil, fmt.Errorf("relay 不存在或已关闭")
			}
			if err := order.wait(kind, p.Seq, timeout); err != nil {
				// A lost predecessor leaves the sequence unrecoverable; close
				// the relay so both ends fail fast instead of wedging.
				if stale := c.takeRelay(p.ID); stale != nil {
					_ = stale.Close()
				}
				return nil, err
			}
			defer order.done(kind)
			limit = proto.RelayPipelineChunk
		}
		if action == proto.ActionRelayWrite {
			if len(p.Data) > limit {
				return nil, fmt.Errorf("relay 写入数据过大")
			}
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Minute))
			_, err := conn.Write(p.Data)
			if err != nil {
				c.takeRelay(p.ID)
				return nil, err
			}
			return json.Marshal(map[string]bool{"written": true})
		}
		max := p.Max
		if max < 1 || max > limit {
			max = limit
		}
		wait := p.WaitMS
		if wait < 1 || wait > relayMaxWaitMS {
			wait = relayMaxWaitMS
		}
		buf := make([]byte, max)
		n, err := relayPollRead(conn, buf, time.Duration(wait)*time.Millisecond, order)
		result := proto.RelayReadResult{Data: buf[:n]}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return json.Marshal(result)
			}
			if err == io.EOF {
				result.EOF = true
				c.takeRelay(p.ID)
				return json.Marshal(result)
			}
			c.takeRelay(p.ID)
			return nil, err
		}
		return json.Marshal(result)
	default:
		return nil, fmt.Errorf("unknown relay action")
	}
}

// relayPollRead waits up to wait for data. A sequenced read (order != nil)
// returns early, empty, once a later read is queued behind it, so only the
// newest read holds the long poll and queued reads never stack their waits.
func relayPollRead(conn net.Conn, buf []byte, wait time.Duration, order *relayOrder) (int, error) {
	deadline := time.Now().Add(wait)
	for {
		until := deadline
		if order != nil {
			if slice := time.Now().Add(relayPollSlice); slice.Before(until) {
				until = slice
			}
		}
		_ = conn.SetReadDeadline(until)
		n, err := conn.Read(buf)
		if n > 0 || err == nil {
			return n, err
		}
		if ne, ok := err.(net.Error); !ok || !ne.Timeout() || order == nil || !time.Now().Before(deadline) || order.queued(relayReadTurn) {
			return n, err
		}
	}
}

func validateMachineWebTarget(address string) error {
	host, rawPort, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("网页目标须为本机 IP:端口")
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("网页目标端口无效")
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return fmt.Errorf("网页目标仅允许 Agent 本机 IP")
	}
	if ip.IsLoopback() {
		return nil
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return fmt.Errorf("读取 Agent 本机地址失败: %w", err)
	}
	for _, iface := range interfaces {
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if network, ok := address.(*net.IPNet); ok && network.IP.Equal(ip) {
				return nil
			}
		}
	}
	return fmt.Errorf("网页目标仅允许 Agent 本机 IP")
}

// serviceConsoleAddress is derived from the Agent's own managed service definition.
// The controller cannot supply a host or port for this relay mode.
func (c *Connector) serviceConsoleAddress(name string) (string, error) {
	if name == "@crest" {
		address, _, err := c.crestConsoleTarget()
		if err != nil {
			return "", err
		}
		return address, nil
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return "", err
	}
	spec := sup.Spec()
	port := 0
	host := "127.0.0.1"
	switch spec.Kind {
	case "nacos":
		if spec.NacosMajor == 3 {
			port = 8080
			data, err := os.ReadFile(filepath.Join(spec.WorkDir, "conf", "application.properties"))
			if err != nil {
				return "", fmt.Errorf("读取 Nacos 控制台配置失败: %w", err)
			}
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
					continue
				}
				key, value, ok := strings.Cut(line, "=")
				if ok && strings.TrimSpace(key) == "nacos.console.port" {
					port, err = strconv.Atoi(strings.TrimSpace(value))
					if err != nil {
						return "", fmt.Errorf("Nacos 控制台端口无效: %w", err)
					}
				}
			}
		} else if spec.NacosMajor == 2 && spec.HealthCheck != nil {
			port, err = strconv.Atoi(spec.HealthCheck.Target)
			if err != nil {
				return "", fmt.Errorf("Nacos 2.x 服务端口无效: %w", err)
			}
		}
	case "minio", "rustfs":
		address := ""
		enabled := ""
		apiAddress := ":9000"
		if spec.Kind == "rustfs" {
			machineEnv, err := readMachineEnv(c.paths)
			if err != nil {
				return "", fmt.Errorf("读取机器环境变量失败: %w", err)
			}
			enabled = machineEnv.Values["RUSTFS_CONSOLE_ENABLE"]
			address = machineEnv.Values["RUSTFS_CONSOLE_ADDRESS"]
			if value := machineEnv.Values["RUSTFS_ADDRESS"]; value != "" {
				apiAddress = value
			}
			if value, ok := spec.Env["RUSTFS_CONSOLE_ENABLE"]; ok {
				enabled = value
			}
			if value, ok := spec.Env["RUSTFS_CONSOLE_ADDRESS"]; ok {
				address = value
			}
			if value, ok := spec.Env["RUSTFS_ADDRESS"]; ok && value != "" {
				apiAddress = value
			}
		}
		for i := 0; i < len(spec.Exec); i++ {
			option := spec.Exec[i]
			if spec.Kind == "rustfs" {
				// A flag without a value: whatever follows does not turn it off.
				if option == "--console-enable" {
					enabled = "true"
				} else if strings.HasPrefix(option, "--console-enable=") {
					enabled = strings.TrimPrefix(option, "--console-enable=")
				}
			}
			if option == "--console-address" && i+1 < len(spec.Exec) {
				address = spec.Exec[i+1]
			} else if strings.HasPrefix(option, "--console-address=") {
				address = strings.TrimPrefix(option, "--console-address=")
			}
			if spec.Kind == "rustfs" {
				if option == "--address" && i+1 < len(spec.Exec) {
					apiAddress = spec.Exec[i+1]
				} else if strings.HasPrefix(option, "--address=") {
					apiAddress = strings.TrimPrefix(option, "--address=")
				}
			}
		}
		if spec.Kind == "rustfs" && disabledConsole(enabled) {
			return "", fmt.Errorf("RustFS 控制台已关闭（RUSTFS_CONSOLE_ENABLE=%s）", enabled)
		}
		if spec.Kind == "rustfs" && address == "" {
			apiPort := listenPort(apiAddress)
			address = rustfsHealthConsoleAddress(spec.HealthCheck, apiPort)
			if address == "" {
				if apiPort == 9001 {
					return "", fmt.Errorf("RustFS S3/API 已占用 9001，请配置独立的 RUSTFS_CONSOLE_ADDRESS")
				}
				address = ":9001"
			}
		}
		if address == "" {
			return "", fmt.Errorf("未找到控制台端口；请在服务启动参数中配置 --console-address")
		}
		configuredHost, rawPort, err := net.SplitHostPort(address)
		if err != nil {
			return "", fmt.Errorf("控制台地址无效: %w", err)
		}
		if configuredHost != "" && configuredHost != "0.0.0.0" {
			if !localConsoleHost(configuredHost) {
				return "", fmt.Errorf("控制台监听地址不是 Agent 本机 IP")
			}
			host = configuredHost
		}
		port, err = strconv.Atoi(rawPort)
		if err != nil {
			return "", fmt.Errorf("控制台端口无效: %w", err)
		}
	default:
		return "", fmt.Errorf("该服务没有 Web 控制台")
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("未找到有效的控制台端口")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func (c *Connector) crestConsoleTarget() (string, string, error) {
	info, err := c.NginxGet()
	if err != nil {
		return "", "", err
	}
	ng, _ := info["config"].(NginxConfig)
	if info["configured"] != true || ng.Type != "crest" {
		return "", "", fmt.Errorf("该机器未配置 Crest")
	}
	if info["running"] != true {
		return "", "", fmt.Errorf("Crest 未运行")
	}
	current := c.nginxCfg()
	if current == nil {
		return "", "", fmt.Errorf("该机器未配置 Crest")
	}
	return crestConsoleTarget(current.ConsoleURL)
}

func crestConsoleTarget(raw string) (string, string, error) {
	if raw == "" {
		return "", "", fmt.Errorf("未配置 Crest 管理页面 URL；请在反向代理设置中填写 Crest 显示的完整地址")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.Hostname() == "" || u.Path != "/ui" {
		return "", "", fmt.Errorf("Crest 管理页面 URL 无效，须为 http://本机IP:端口/ui?token=…")
	}
	host, rawPort := u.Hostname(), u.Port()
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return "", "", fmt.Errorf("Crest 控制页面端口无效")
	}
	if u.Query().Get("token") == "" {
		return "", "", fmt.Errorf("Crest 管理页面 URL 缺少 token")
	}
	if host == "0.0.0.0" || host == "localhost" {
		host = "127.0.0.1"
	} else if host == "::" {
		host = "::1"
	} else if !localConsoleHost(host) {
		return "", "", fmt.Errorf("Crest 管理页面地址不是 Agent 本机 IP")
	}
	return net.JoinHostPort(host, rawPort), u.RequestURI(), nil
}

func disabledConsole(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "false", "0", "no", "off":
		return true
	}
	return false
}

func listenPort(address string) int {
	_, rawPort, err := net.SplitHostPort(address)
	if err != nil {
		rawPort = address
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return 0
	}
	return port
}

func rustfsHealthConsoleAddress(hc *HealthCheck, apiPort int) string {
	if hc == nil {
		return ""
	}
	address := strings.TrimSpace(hc.Target)
	if hc.Type == "http" {
		u, err := url.Parse(address)
		if err != nil || u.Host == "" {
			return ""
		}
		address = u.Host
	} else if hc.Type != "tcp" {
		return ""
	}
	port := listenPort(address)
	if port == 0 || port == apiPort {
		return ""
	}
	if _, _, err := net.SplitHostPort(address); err == nil {
		return address
	}
	return net.JoinHostPort("", strconv.Itoa(port))
}

func localConsoleHost(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.Equal(ip) {
			return true
		}
	}
	return false
}

func (c *Connector) takeRelay(id string) net.Conn {
	c.relayMu.Lock()
	defer c.relayMu.Unlock()
	conn := c.relays[id]
	delete(c.relays, id)
	if timer := c.relayTimers[id]; timer != nil {
		timer.Stop()
	}
	delete(c.relayTimers, id)
	delete(c.relayTimeouts, id)
	if order := c.relayOrders[id]; order != nil {
		order.close()
		delete(c.relayOrders, id)
	}
	return conn
}

func (c *Connector) touchRelay(id string) net.Conn {
	c.relayMu.Lock()
	defer c.relayMu.Unlock()
	conn := c.relays[id]
	if conn != nil {
		if timer := c.relayTimers[id]; timer != nil {
			timeout := c.relayTimeouts[id]
			if timeout <= 0 {
				timeout = relayIdleTimeout
			}
			timer.Reset(timeout)
		}
	}
	return conn
}

func relayTargetAllowed(rules []string, address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || len(rules) == 0 {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	for _, rule := range rules {
		ruleHost, rulePort, err := net.SplitHostPort(strings.TrimSpace(rule))
		if err != nil || rulePort != port {
			continue
		}
		ruleHost = strings.Trim(ruleHost, "[]")
		if strings.EqualFold(host, ruleHost) {
			return true
		}
		if _, network, err := net.ParseCIDR(ruleHost); err == nil && ip != nil && network.Contains(ip) {
			return true
		}
	}
	return false
}
