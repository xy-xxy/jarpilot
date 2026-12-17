package agent

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

const (
	statusPushInterval = 10 * time.Second
	agentReadTimeout   = 90 * time.Second
	reconnectMin       = 5 * time.Second
	reconnectMax       = 30 * time.Second
)

// Connector 维持到控制端的反向长连接，断线自动重连
type Connector struct {
	cfg    *AgentConfig
	mgr    *Manager
	paths  Paths
	nodeID string
	stopCh chan struct{}
	doneCh chan struct{}
	// cfgMu 保护 cfg.Nginx（面板可运行期修改，其余字段启动后只读）
	cfgMu         sync.RWMutex
	dbmgr         *DBManager
	upgradeMu     sync.Mutex
	envMu         sync.Mutex
	jdkMu         sync.Mutex
	relayMu       sync.Mutex
	controlGateMu sync.Mutex
	controlGate   *controlHandshakeGate
	relays        map[string]net.Conn
	relayTimers   map[string]*time.Timer
	relayTimeouts map[string]time.Duration
	relayOrders   map[string]*relayOrder
	terminals     terminalManager
	sysPkgOnce    sync.Once
	sysPkg        *sysPkgManager
	rebootMu      sync.Mutex
	rebootAt      time.Time
	rebootTimer   *time.Timer
	rebootExec    func() error
	resourceTune  *resourceTuner
	// nginxOpMu lets one thing at a time start, stop, reload or replace the
	// reverse proxy, or change its settings. NginxGet never waits for it.
	nginxOpMu sync.Mutex
	// nginxWatchMu guards nginxWatch; no command runs while it is held.
	nginxWatchMu sync.Mutex
	nginxWatch   nginxWatchState
}

func (c *Connector) nginxCfg() *NginxConfig {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.cfg.Nginx
}

func NewConnector(cfg *AgentConfig, mgr *Manager, paths Paths) (*Connector, error) {
	id, err := loadOrCreateNodeID(paths)
	if err != nil {
		return nil, err
	}
	c := &Connector{
		cfg: cfg, mgr: mgr, paths: paths, nodeID: id,
		stopCh: make(chan struct{}), doneCh: make(chan struct{}),
		dbmgr: NewDBManager(paths.Base), rebootExec: executeMachineReboot,
		resourceTune: newResourceTuner(paths),
	}
	// Usage targets end with the Agent; only what a crash left behind is dealt
	// with here.
	c.resourceTune.recoverBallast()
	c.restoreMachineReboot()
	c.loadNginxWatch()
	return c, nil
}

func loadOrCreateNodeID(paths Paths) (string, error) {
	path := paths.Base + string(os.PathSeparator) + "node_id"
	if data, err := os.ReadFile(path); err == nil {
		id := strings.TrimSpace(string(data))
		if id != "" {
			return id, nil
		}
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	id := hex.EncodeToString(buf)
	// Atomic so an interrupted first start cannot leave an empty ID file, which
	// would make the machine reappear as a new node.
	if err := securefile.WriteFile(path, []byte(id+"\n")); err != nil {
		return "", err
	}
	return id, nil
}

// NormalizeServerURL 补全 scheme 和路径：host:7700 -> ws://host:7700/ws/agent
func NormalizeServerURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if strings.HasPrefix(u, "http://") {
		u = "ws://" + strings.TrimPrefix(u, "http://")
	} else if strings.HasPrefix(u, "https://") {
		u = "wss://" + strings.TrimPrefix(u, "https://")
	} else if !strings.HasPrefix(u, "ws://") && !strings.HasPrefix(u, "wss://") {
		u = "ws://" + u
	}
	if !strings.HasSuffix(u, "/ws/agent") {
		u += "/ws/agent"
	}
	return u
}

func (c *Connector) Run() {
	defer close(c.doneCh)
	url := NormalizeServerURL(c.cfg.ServerURL)
	delay := reconnectMin
	for {
		select {
		case <-c.stopCh:
			return
		default:
		}
		err := c.sessionSecure(url)
		if errors.Is(err, errLegacyControlServer) {
			log.Printf("控制端尚不支持加密控制连接，临时使用旧版 WebSocket；升级控制端后将自动加密")
			err = c.session(url)
		}
		select {
		case <-c.stopCh:
			return
		default:
		}
		if err != nil {
			log.Printf("控制端连接断开: %v，%s 后重连", err, delay)
		}
		select {
		case <-c.stopCh:
			return
		case <-time.After(delay):
		}
		delay *= 2
		if delay > reconnectMax {
			delay = reconnectMax
		}
	}
}

func (c *Connector) Stop() {
	close(c.stopCh)
	c.stopResourceTune(resourceTuneStopTimeout)
	select {
	case <-c.doneCh:
	case <-time.After(3 * time.Second):
	}
}

func (c *Connector) session(url string) error {
	header := http.Header{}
	header.Set("X-JarPilot-Token", c.cfg.Token)
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	if strings.HasPrefix(url, "wss://") {
		cfg, err := c.tlsConfig()
		if err != nil {
			return err
		}
		dialer.TLSClientConfig = cfg
	}
	conn, _, err := dialer.Dial(url, header)
	if err != nil {
		return fmt.Errorf("连接 %s 失败: %w", url, err)
	}
	defer conn.Close()
	conn.SetReadLimit(32 << 20)
	log.Printf("已连接控制端 %s (node_id=%s)", url, c.nodeID)

	var writeMu sync.Mutex
	send := func(m *proto.Message) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(m)
	}

	if err := send(&proto.Message{Type: proto.TypeRegister, Node: c.nodeInfo(false)}); err != nil {
		return err
	}
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(agentReadTimeout))
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.PongMessage, []byte(appData))
	})
	return c.serveSession(controlSession{
		send:  send,
		close: func() { conn.Close() },
		read: func() (*proto.Message, error) {
			_ = conn.SetReadDeadline(time.Now().Add(agentReadTimeout))
			var msg proto.Message
			if err := conn.ReadJSON(&msg); err != nil {
				return nil, err
			}
			return &msg, nil
		},
	})
}

func (c *Connector) tlsConfig() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.cfg.TLSCAFile == "" {
		return cfg, nil
	}
	b, err := os.ReadFile(c.cfg.TLSCAFile)
	if err != nil {
		return nil, err
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("TLS CA 文件无有效证书: %s", c.cfg.TLSCAFile)
	}
	cfg.RootCAs = pool
	return cfg, nil
}

func (c *Connector) pushStatus(send func(*proto.Message) error) error {
	data, err := json.Marshal(c.mgr.List())
	if err != nil {
		return err
	}
	return send(&proto.Message{Type: proto.TypeStatus, Services: data})
}

// actionsDuringUpgrade stay available while a new Agent binary is downloaded
// and business processes are handed over: read-only status, reboot control,
// and traffic on relays that are already open, which carry downstream Agents
// and proxies through this jump host and must not drop during a download that
// can take minutes. Opening new relays stays blocked.
var actionsDuringUpgrade = map[string]bool{
	proto.ActionPing: true, proto.ActionList: true, proto.ActionGet: true, proto.ActionSysInfo: true,
	proto.ActionLogs: true, proto.ActionMachineRebootStatus: true, proto.ActionMachineRebootCancel: true,
	proto.ActionMachineEnvGet: true, proto.ActionSystemTimeGet: true, proto.ActionResourceTuneGet: true,
	proto.ActionRelayRead: true, proto.ActionRelayWrite: true, proto.ActionRelayClose: true,
}

func (c *Connector) handle(msg *proto.Message, downloaders ...fileDownloader) (json.RawMessage, error) {
	if c.mgr.UpgradeInProgress() && !actionsDuringUpgrade[msg.Action] {
		return nil, fmt.Errorf("Agent 正在交接业务进程，请稍后再操作")
	}
	handler := actionHandlers[msg.Action]
	if handler == nil {
		return nil, fmt.Errorf("未知操作 %q", msg.Action)
	}
	return handler(c, msg, downloaders)
}

func okResult(err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "ok"})
}
