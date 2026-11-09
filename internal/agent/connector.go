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
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"jarpilot/internal/proto"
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
	rebootMu      sync.Mutex
	rebootAt      time.Time
	rebootTimer   *time.Timer
	rebootExec    func() error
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
	}
	c.restoreMachineReboot()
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
	if err := os.WriteFile(path, []byte(id+"\n"), 0o644); err != nil {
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

	host, _ := os.Hostname()
	name := c.cfg.NodeName
	if name == "" {
		name = host
	}
	if err := send(&proto.Message{
		Type: proto.TypeRegister,
		Node: &proto.NodeInfo{
			ID: c.nodeID, Name: name,
			OS: runtime.GOOS, Arch: runtime.GOARCH,
			Version: Version, DataDir: c.paths.Base, IP: localIP(),
			PreserveUpgrade: true, ExistingServices: true, ManagedProcesses: true, StartDependencies: true, WebBackups: true, WebDirNotes: true, WebRollback: true, BackupDelete: true, BackupNotes: true, DBData: true, SQLBatch: true, MachineReboot: true, RebootControl: true, FileManage: true, FileDownload: true, FrontendOnly: true, NginxDirManage: true, NginxFileRename: true, LatencyProbe: true, JarPreflight: true, SafeDeploy: true, NacosInstall: true, NacosManage: true, BinaryServiceInstall: true, ServiceConsole: true, CrestConsole: true, JdkCertImport: true, MachineEnv: true, SystemTime: true, TerminalExec: true,
		},
	}); err != nil {
		return err
	}
	if err := c.pushStatus(send); err != nil {
		return err
	}

	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(agentReadTimeout))
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.PongMessage, []byte(appData))
	})

	stopPush := make(chan struct{})
	defer close(stopPush)
	go func() {
		ticker := time.NewTicker(statusPushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopPush:
				return
			case <-c.stopCh:
				conn.Close()
				return
			case <-ticker.C:
				if err := c.pushStatus(send); err != nil {
					conn.Close()
					return
				}
			}
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(agentReadTimeout))
		var msg proto.Message
		if err := conn.ReadJSON(&msg); err != nil {
			return err
		}
		if msg.Type != proto.TypeReq {
			continue
		}
		// 异步处理：jar 下载等耗时操作不阻塞后续指令
		m := msg
		go func() {
			data, err := c.handle(&m)
			resp := &proto.Message{Type: proto.TypeResp, ID: m.ID}
			if err != nil {
				resp.Error = err.Error()
			} else {
				resp.OK = true
				resp.Data = data
			}
			_ = send(resp)
		}()
	}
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

func (c *Connector) handle(msg *proto.Message, downloaders ...fileDownloader) (json.RawMessage, error) {
	switch msg.Action {
	case proto.ActionRelayOpen, proto.ActionRelayRead, proto.ActionRelayWrite, proto.ActionRelayClose:
		return c.handleRelay(msg.Action, msg.Payload)
	}
	if c.mgr.UpgradeInProgress() && msg.Action != proto.ActionPing && msg.Action != proto.ActionList && msg.Action != proto.ActionGet && msg.Action != proto.ActionSysInfo && msg.Action != proto.ActionLogs && msg.Action != proto.ActionMachineRebootStatus && msg.Action != proto.ActionMachineRebootCancel && msg.Action != proto.ActionMachineEnvGet && msg.Action != proto.ActionSystemTimeGet {
		return nil, fmt.Errorf("Agent 正在交接业务进程，请稍后再操作")
	}
	switch msg.Action {
	case proto.ActionTerminalExec:
		var p proto.TerminalExecPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		result, err := c.runTerminalCommand(p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	case proto.ActionSystemTimeGet:
		return json.Marshal(currentSystemTime())
	case proto.ActionSystemTimeSet:
		var p proto.SystemTimePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		result, err := syncSystemTime(p, platformSetZone, platformSetClock, time.Now)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	case proto.ActionMachineEnvGet:
		result, err := readMachineEnv(c.paths)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	case proto.ActionMachineEnvSet:
		var p MachineEnvPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		c.envMu.Lock()
		defer c.envMu.Unlock()
		current, err := readMachineEnv(c.paths)
		if err != nil {
			return nil, err
		}
		if p.Expected == "" || p.Expected != current.Revision {
			return nil, fmt.Errorf("机器环境变量已变化，请刷新后重试")
		}
		updated, err := writeMachineEnv(c.paths, p.Values)
		if err != nil {
			return nil, err
		}
		return json.Marshal(updated)
	case proto.ActionPing:
		return json.RawMessage(`{}`), nil
	case proto.ActionJarPreflight:
		var spec ServiceSpec
		if err := json.Unmarshal(msg.Payload, &spec); err != nil {
			return nil, err
		}
		if err := spec.Validate(); err != nil {
			return nil, err
		}
		if _, err := os.Stat(spec.JarPath); err != nil {
			return nil, fmt.Errorf("读取目标 JAR 失败: %w", err)
		}
		result, err := CheckJarCompatibility(&spec, c.cfg, spec.JarPath)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	case proto.ActionClearLogs, proto.ActionAgentLogClear, proto.ActionNginxLogClear:
		var p proto.LogsPayload
		if len(msg.Payload) > 0 {
			if err := json.Unmarshal(msg.Payload, &p); err != nil {
				return nil, err
			}
		}
		switch msg.Action {
		case proto.ActionClearLogs:
			return okResult(c.ClearLogs(msg.Name, p))
		case proto.ActionAgentLogClear:
			return okResult(c.ClearAgentLog(p))
		default:
			return okResult(c.ClearNginxLog(p))
		}
	case proto.ActionInspectExisting:
		var p struct {
			PID int `json:"pid"`
		}
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := InspectExisting(p.PID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionListJavaProcesses:
		processes, err := ListManagedProcesses()
		if err != nil {
			return nil, err
		}
		return json.Marshal(processes)
	case proto.ActionAddExisting:
		var p ExistingServicePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		if err := c.mgr.RegisterExisting(p); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"result": "created", "adopted": p.PID > 0})
	case proto.ActionList:
		return json.Marshal(c.mgr.List())
	case proto.ActionMachineReboot:
		status, err := c.scheduleMachineReboot()
		if err != nil {
			return nil, err
		}
		return json.Marshal(status)
	case proto.ActionMachineRebootStatus:
		return json.Marshal(c.machineRebootStatus())
	case proto.ActionMachineRebootCancel:
		status, err := c.cancelMachineReboot()
		if err != nil {
			return nil, err
		}
		return json.Marshal(status)
	case proto.ActionGet:
		sup, err := c.mgr.Get(msg.Name)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"spec": sup.Spec(), "status": sup.Status()})
	case proto.ActionAdd:
		var spec ServiceSpec
		if err := json.Unmarshal(msg.Payload, &spec); err != nil {
			return nil, err
		}
		if err := c.mgr.Add(&spec); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"result": "created"})
	case proto.ActionUpsert:
		var spec ServiceSpec
		if err := json.Unmarshal(msg.Payload, &spec); err != nil {
			return nil, err
		}
		if msg.Name != "" {
			spec.Name = msg.Name
		}
		created, err := c.mgr.Upsert(&spec)
		if err != nil {
			return nil, err
		}
		result := "updated"
		if created {
			result = "created"
		}
		return json.Marshal(map[string]string{"result": result})
	case proto.ActionRemove:
		return okResult(c.mgr.Remove(msg.Name))
	case proto.ActionStart, proto.ActionStop, proto.ActionRestart:
		sup, err := c.mgr.Get(msg.Name)
		if err != nil {
			return nil, err
		}
		switch msg.Action {
		case proto.ActionStart:
			err = c.mgr.StartWithDependencies(msg.Name)
		case proto.ActionStop:
			err = sup.Stop()
		default:
			err = c.mgr.RestartWithDependencies(msg.Name)
		}
		return okResult(err)
	case proto.ActionUpdateJar:
		var p proto.UpdateJarPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		log.Printf("收到 jar 更新指令: %s (%d bytes)", msg.Name, p.Size)
		out, err := c.UpdateJar(msg.Name, p, downloaders...)
		if err != nil {
			log.Printf("jar 更新失败 %s: %v", msg.Name, err)
			return nil, err
		}
		log.Printf("jar 更新完成 %s (备份 %v)", msg.Name, out["backup"])
		return json.Marshal(out)
	case proto.ActionPutFile:
		var p proto.PutFilePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.PutFile(msg.Name, p, downloaders...)
		if err != nil {
			log.Printf("文件推送失败 %s: %v", msg.Name, err)
			return nil, err
		}
		log.Printf("文件推送完成 %s -> %v", msg.Name, out["path"])
		return json.Marshal(out)
	case proto.ActionSysInfo:
		return json.Marshal(CollectSysInfo(c.paths.Base))
	case proto.ActionAgentUpdate:
		var p proto.PutFilePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		log.Printf("收到 agent 升级指令 (%d bytes)", p.Size)
		out, err := c.AgentUpdate(p, downloaders...)
		if err != nil {
			log.Printf("agent 升级失败: %v", err)
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionDBList:
		return json.Marshal(map[string]any{"conns": c.dbmgr.List()})
	case proto.ActionDBSet:
		var dc proto.DBConn
		if err := json.Unmarshal(msg.Payload, &dc); err != nil {
			return nil, err
		}
		if err := c.dbmgr.Set(dc); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"result": "ok"})
	case proto.ActionDBRemove:
		var pp proto.DBNamePayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		if err := c.dbmgr.RemoveExpected(pp.Name, pp.Expected); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"result": "ok"})
	case proto.ActionDBPing:
		var pp proto.DBNamePayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.dbmgr.PingExpected(pp.Name, pp.Expected)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionDBQuery:
		var pp proto.DBQueryPayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.dbmgr.QueryExpected(pp.Name, pp.Query, pp.Expected)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionDBBatch:
		var pp proto.DBQueryPayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.dbmgr.QueryBatchExpected(pp.Name, pp.Query, pp.Expected)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionDBData:
		var pp proto.DBDataPayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.dbmgr.Data(pp)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionAgentLog:
		var p proto.LogsPayload
		if len(msg.Payload) > 0 {
			_ = json.Unmarshal(msg.Payload, &p)
		}
		if p.Lines > 10000 {
			p.Lines = 10000
		}
		file, err := agentLogFileName(p)
		if err != nil {
			return nil, err
		}
		path, err := ResolveLogFile(c.paths.LogsDir(), file)
		if err != nil {
			return nil, err
		}
		lines, err := ReadLastLines(path, p.Lines)
		if err != nil {
			return nil, err
		}
		DecodeLogLines(lines, p.Encoding)
		return json.Marshal(map[string]any{"lines": lines})
	case proto.ActionExportSpecs:
		specs := c.mgr.AllSpecs()
		return json.Marshal(map[string]any{"specs": specs, "node": c.cfg.NodeName})
	case proto.ActionJdkList:
		list, err := c.JdkList()
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"jdks": list})
	case proto.ActionJdkInstall:
		var p proto.JdkInstallPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		log.Printf("收到 JDK 安装指令: %s (%d bytes)", p.Name, p.Size)
		out, err := c.JdkInstall(p, downloaders...)
		if err != nil {
			log.Printf("JDK 安装失败 %s: %v", p.Name, err)
			return nil, err
		}
		log.Printf("JDK 已安装 %s -> %v (java=%v)", p.Name, out["path"], out["has_java"])
		return json.Marshal(out)
	case proto.ActionJdkCertImport:
		var p proto.JdkCertImportPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.JdkCertImport(p, downloaders...)
		if err != nil {
			return nil, err
		}
		log.Printf("JDK %s 已导入证书，别名 %s", p.Name, p.Alias)
		return json.Marshal(out)
	case proto.ActionNacosInstall:
		var p proto.NacosInstallPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.NacosInstall(p, downloaders...)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionNacosManage:
		var p proto.NacosManagePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.NacosManage(msg.Name, p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionBinaryServiceInstall:
		var p proto.BinaryServiceInstallPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.BinaryServiceInstall(p, downloaders...)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionJdkDelete:
		var p proto.JdkNamePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.JdkDelete(p)
		if err != nil {
			return nil, err
		}
		log.Printf("JDK 已删除: %s", p.Name)
		return json.Marshal(out)
	case proto.ActionNginxGet:
		out, err := c.NginxGet()
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionCrestConsoleInfo:
		_, path, err := c.crestConsoleTarget()
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"path": path})
	case proto.ActionNginxDiscover:
		out, err := DiscoverRunningNginx()
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"processes": out})
	case proto.ActionNginxSet:
		var p NginxConfig
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.NginxSet(p)
		if err != nil {
			return nil, err
		}
		log.Printf("nginx 配置已更新: %+v", p)
		return json.Marshal(out)
	case proto.ActionNginxFiles:
		var p proto.FilePathPayload
		if len(msg.Payload) > 0 {
			if err := json.Unmarshal(msg.Payload, &p); err != nil {
				return nil, err
			}
		}
		var out map[string]any
		var err error
		if p.Tree {
			out, err = c.NginxFileTree(p)
		} else {
			out, err = c.NginxFiles()
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionNginxRead:
		var p proto.FilePathPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.NginxRead(p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionNginxReadChunk:
		var p proto.FileChunkPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.ReadNginxFileChunk(p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionNginxWrite:
		var p proto.WriteFilePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.NginxWrite(p)
		if err != nil {
			return nil, err
		}
		log.Printf("nginx 配置文件已保存: %s", p.Path)
		return json.Marshal(out)
	case proto.ActionNginxPutFile:
		var p proto.PutFilePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.NginxPutFile(p, downloaders...)
		if err != nil {
			log.Printf("反向代理文件上传失败 %s: %v", p.Path, err)
			return nil, err
		}
		log.Printf("反向代理文件已上传: %v", out["path"])
		return json.Marshal(out)
	case proto.ActionNginxLogList:
		out, err := c.NginxLogList()
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionNginxLogTail:
		var pp proto.LogsPayload
		if len(msg.Payload) > 0 {
			_ = json.Unmarshal(msg.Payload, &pp)
		}
		out, err := c.NginxLogTail(pp)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionNginxDeleteFile:
		var pp proto.FilePathPayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.NginxDeleteFile(pp)
		if err != nil {
			return nil, err
		}
		log.Printf("反代配置文件已删除: %s", pp.Path)
		return json.Marshal(out)
	case proto.ActionNginxRenameFile:
		var pp proto.RenameFilePayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.NginxRenameFile(pp)
		if err != nil {
			return nil, err
		}
		log.Printf("反代配置文件已重命名: %s -> %s", pp.Path, out["path"])
		return json.Marshal(out)
	case proto.ActionNginxRenameDir:
		var pp proto.RenameFilePayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.NginxRenameDir(pp)
		if err != nil {
			return nil, err
		}
		log.Printf("反代配置目录已重命名: %s -> %s", pp.Path, out["path"])
		return json.Marshal(out)
	case proto.ActionNginxDeleteDir:
		var pp proto.FilePathPayload
		if err := json.Unmarshal(msg.Payload, &pp); err != nil {
			return nil, err
		}
		out, err := c.NginxDeleteDir(pp)
		if err != nil {
			return nil, err
		}
		log.Printf("反代配置目录已删除: %s", pp.Path)
		return json.Marshal(out)
	case proto.ActionNginxExec:
		var p proto.NginxExecPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.NginxExec(p)
		if err != nil {
			return nil, err
		}
		log.Printf("nginx %s 执行: ok=%v", p.Op, out["ok"])
		return json.Marshal(out)
	case proto.ActionListFiles:
		var p proto.FilePathPayload
		if len(msg.Payload) > 0 {
			if err := json.Unmarshal(msg.Payload, &p); err != nil {
				return nil, err
			}
		}
		if p.Tree {
			out, err := c.ListFileTree(msg.Name, p)
			if err != nil {
				return nil, err
			}
			return json.Marshal(out)
		}
		files, err := c.ListFiles(msg.Name, p.Scope)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"files": files})
	case proto.ActionWebBackup, proto.ActionWebBackups:
		var p proto.FilePathPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		var out map[string]any
		var err error
		if msg.Action == proto.ActionWebBackup {
			out, err = c.PrepareWebBackup(msg.Name, p.Scope, p.Note)
		} else {
			out, err = c.ListWebBackups(msg.Name, p.Scope)
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionWebRollback:
		var p proto.WebRollbackPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.RollbackWebDir(msg.Name, p)
		if err != nil {
			return nil, err
		}
		log.Printf("前端目录已回滚 %s scope=%q file=%s", msg.Name, p.Scope, p.File)
		return json.Marshal(out)
	case proto.ActionRenameDir:
		var p proto.RenameDirPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.RenameWebDir(msg.Name, p)
		if err != nil {
			return nil, err
		}
		log.Printf("前端目录重命名 %s: %v -> %v", msg.Name, out["from"], out["to"])
		return json.Marshal(out)
	case proto.ActionReadFile:
		var p proto.FilePathPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.ReadFile(msg.Name, p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionReadFileChunk:
		var p proto.FileChunkPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.ReadServiceFileChunk(msg.Name, p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionRenameFile:
		var p proto.RenameFilePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.RenameFile(msg.Name, p)
		if err != nil {
			return nil, err
		}
		log.Printf("已重命名文件 %s/%s -> %s", msg.Name, p.Path, p.NewName)
		return json.Marshal(out)
	case proto.ActionCreateDir:
		var p proto.FilePathPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.CreateServiceDir(msg.Name, p.Path)
		if err != nil {
			return nil, err
		}
		log.Printf("已创建服务文件夹 %s/%s", msg.Name, p.Path)
		return json.Marshal(out)
	case proto.ActionMoveFile:
		var p proto.MoveFilePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.MoveServiceFile(msg.Name, p)
		if err != nil {
			return nil, err
		}
		log.Printf("已移动服务文件 %s/%s -> %s", msg.Name, p.Path, p.Destination)
		return json.Marshal(out)
	case proto.ActionDeleteFile:
		var p proto.FilePathPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.DeleteFile(msg.Name, p)
		if err != nil {
			return nil, err
		}
		log.Printf("已删除文件 %s/%s", msg.Name, p.Path)
		return json.Marshal(out)
	case proto.ActionWriteFile:
		var p proto.WriteFilePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.WriteFile(msg.Name, p)
		if err != nil {
			log.Printf("在线编辑写入失败 %s %s: %v", msg.Name, p.Path, err)
			return nil, err
		}
		log.Printf("在线编辑已保存 %s %s", msg.Name, p.Path)
		return json.Marshal(out)
	case proto.ActionDeleteBackup:
		var p proto.DeleteBackupPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.DeleteBackup(msg.Name, p)
		if err != nil {
			return nil, err
		}
		log.Printf("已删除备份 %s scope=%q file=%s", msg.Name, p.Scope, p.File)
		return json.Marshal(out)
	case proto.ActionBackups:
		infos, err := c.ListBackups(msg.Name)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"backups": infos})
	case proto.ActionSetBackupNote:
		var p proto.BackupNotePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
		out, err := c.SetBackupNote(msg.Name, p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case proto.ActionRollback:
		var p proto.RollbackPayload
		if len(msg.Payload) > 0 {
			_ = json.Unmarshal(msg.Payload, &p)
		}
		out, err := c.Rollback(msg.Name, p)
		if err != nil {
			log.Printf("回滚失败 %s: %v", msg.Name, err)
			return nil, err
		}
		log.Printf("回滚完成 %s -> %v", msg.Name, out["restored"])
		return json.Marshal(out)
	case proto.ActionLogs:
		sup, err := c.mgr.Get(msg.Name)
		if err != nil {
			return nil, err
		}
		var p proto.LogsPayload
		if len(msg.Payload) > 0 {
			_ = json.Unmarshal(msg.Payload, &p)
		}
		if p.Lines > 10000 {
			p.Lines = 10000
		}
		base := c.paths.LogsDir()
		file := msg.Name + ".log"
		if p.File != "" {
			// 查看服务目录内任意日志文件（logback 滚动文件等）
			base, err = c.serviceBaseDir(sup)
			if err != nil {
				return nil, err
			}
			file = p.File
		} else if p.Prev {
			file += ".1"
		}
		path, err := containedPath(base, file)
		if err != nil {
			return nil, err
		}
		lines, err := ReadLastLines(path, p.Lines)
		if err != nil {
			return nil, err
		}
		DecodeLogLines(lines, p.Encoding)
		return json.Marshal(map[string]any{"lines": lines})
	default:
		return nil, fmt.Errorf("未知操作 %q", msg.Action)
	}
}

func okResult(err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "ok"})
}
