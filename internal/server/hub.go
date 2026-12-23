package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

const (
	serverReadTimeout = 75 * time.Second
	pingInterval      = 25 * time.Second
	latencyInterval   = 10 * time.Second
	latencyTimeout    = 5 * time.Second
	rpcTimeout        = 30 * time.Second
)

type nodeEntry struct {
	info         proto.NodeInfo
	label        string // 中文名/备注，控制端维护
	remoteIP     string // 连入时观察到的来源 IP（agent 未上报 IP 时兜底）
	lastSeen     time.Time
	services     json.RawMessage
	conn         *agentConn // nil = 离线
	latencyMs    *int64
	latencyError bool
}

// agentConn 抽象一条已建立的控制连接（反向 WS 或正向 TCP 皆可），
// 用函数式读写解耦具体传输
type agentConn struct {
	dialEndpoint string // empty for Agent-initiated WebSocket connections
	// 正向拨号的本地地址；非空表示文件复用 TCP 通道，WS 连接留空。
	localHost string
	writeFn   func(*proto.Message) error
	closeFn   func()
	writeMu   sync.Mutex

	pendingMu   sync.Mutex
	pending     map[string]chan *proto.Message
	closed      bool
	fileMu      sync.Mutex
	files       map[string]*fileGrant
	filesClosed bool
}

func (c *agentConn) send(m *proto.Message) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.writeFn(m)
}

type NodeView struct {
	ID                     string          `json:"id"`
	Name                   string          `json:"name"`
	Label                  string          `json:"label,omitempty"`
	GroupID                string          `json:"group_id"`
	OS                     string          `json:"os"`
	Arch                   string          `json:"arch"`
	Version                string          `json:"version"`
	DataDir                string          `json:"data_dir"`
	IP                     string          `json:"ip,omitempty"`
	Online                 bool            `json:"online"`
	LastSeen               time.Time       `json:"last_seen"`
	Services               json.RawMessage `json:"services"`
	PreserveUpgrade        bool            `json:"preserve_upgrade,omitempty"`
	AgentCompressedUpgrade bool            `json:"agent_compressed_upgrade,omitempty"`
	ExistingServices       bool            `json:"existing_services,omitempty"`
	ManagedProcesses       bool            `json:"managed_processes,omitempty"`
	StartDependencies      bool            `json:"start_dependencies,omitempty"`
	WebBackups             bool            `json:"web_backups,omitempty"`
	WebDirectorySync       bool            `json:"web_directory_sync,omitempty"`
	WebDirNotes            bool            `json:"web_dir_notes,omitempty"`
	WebRollback            bool            `json:"web_rollback,omitempty"`
	BackupDelete           bool            `json:"backup_delete,omitempty"`
	BackupNotes            bool            `json:"backup_notes,omitempty"`
	DBData                 bool            `json:"db_data,omitempty"`
	DBDataV2               bool            `json:"db_data_v2,omitempty"`
	DBTypes                []string        `json:"db_types,omitempty"`
	SQLBatch               bool            `json:"sql_batch,omitempty"`
	MachineReboot          bool            `json:"machine_reboot,omitempty"`
	RebootControl          bool            `json:"reboot_control,omitempty"`
	RebootAllowed          bool            `json:"reboot_allowed,omitempty"`
	FileManage             bool            `json:"file_manage,omitempty"`
	FileDownload           bool            `json:"file_download,omitempty"`
	FrontendOnly           bool            `json:"frontend_only,omitempty"`
	NginxDirManage         bool            `json:"nginx_dir_manage,omitempty"`
	NginxFileRename        bool            `json:"nginx_file_rename,omitempty"`
	NginxInstall           bool            `json:"nginx_install,omitempty"`
	ProxyAutoRestart       bool            `json:"proxy_auto_restart,omitempty"`
	CrestDiscovery         bool            `json:"crest_discovery,omitempty"`
	LatencyProbe           bool            `json:"latency_probe,omitempty"`
	LatencyMs              *int64          `json:"latency_ms,omitempty"`
	LatencyError           bool            `json:"latency_error,omitempty"`
	JarPreflight           bool            `json:"jar_preflight,omitempty"`
	SafeDeploy             bool            `json:"safe_deploy,omitempty"`
	NacosInstall           bool            `json:"nacos_install,omitempty"`
	TomcatInstall          bool            `json:"tomcat_install,omitempty"`
	NacosManage            bool            `json:"nacos_manage,omitempty"`
	BinaryServiceInstall   bool            `json:"binary_service_install,omitempty"`
	BinaryPackages         bool            `json:"binary_packages,omitempty"`
	NacosMode              bool            `json:"nacos_mode,omitempty"`
	NacosDatabase          bool            `json:"nacos_database,omitempty"`
	RemoveFiles            bool            `json:"remove_files,omitempty"`
	DiskMount              bool            `json:"disk_mount,omitempty"`
	SystemPackages         bool            `json:"system_packages,omitempty"`
	ServiceConsole         bool            `json:"service_console,omitempty"`
	CrestConsole           bool            `json:"crest_console,omitempty"`
	JdkCertImport          bool            `json:"jdk_cert_import,omitempty"`
	JdkRegister            bool            `json:"jdk_register,omitempty"`
	MachineEnv             bool            `json:"machine_env,omitempty"`
	SystemTime             bool            `json:"system_time,omitempty"`
	TerminalExec           bool            `json:"terminal_exec,omitempty"`
	TerminalStream         bool            `json:"terminal_stream,omitempty"`
	Containers             bool            `json:"containers,omitempty"`
	MachineFiles           bool            `json:"machine_files,omitempty"`
	MachineFileAdvanced    bool            `json:"machine_file_advanced,omitempty"`
	MachineFileMkdir       bool            `json:"machine_file_mkdir,omitempty"`
	MachineWebProxy        bool            `json:"machine_web_proxy,omitempty"`
	AgentUpgrading         bool            `json:"agent_upgrading,omitempty"`
	EncryptedControl       bool            `json:"encrypted_control,omitempty"`
	TransferPause          bool            `json:"transfer_pause,omitempty"`
	ResourceTune           bool            `json:"resource_tune,omitempty"`
	ServiceUpdateTimes     bool            `json:"service_update_times,omitempty"`
}

type Hub struct {
	mu                  sync.Mutex
	nodes               map[string]*nodeEntry
	nodeEvents          map[string]chan struct{} // closed and replaced whenever a node connects/disconnects
	groups              map[string]string        // Controller-owned group ID -> display name.
	nodeGroups          map[string]string        // Includes hidden historical node assignments.
	nodeOrders          map[string][]string      // Group ID -> manually ordered stable node IDs.
	groupOrder          []string                 // Custom group IDs; empty means name order, root is implicit.
	groupStatePath      string
	groupLoadErr        error
	token               string
	statePath           string
	allowedOrigins      []string
	seq                 uint64
	upgradingNodes      map[string]*upgradeReservation
	activeNodeMutations map[string]int
	observer            hubObserver
	// fileSendLimit paces the file chunks sent to Agents (transfer limits).
	fileSendLimit atomic.Pointer[rateLimiter]
}

func (h *Hub) setFileSendLimit(limit *rateLimiter) { h.fileSendLimit.Store(limit) }

// hubObserver is notified, outside the hub lock, of connection and service
// status changes (the alert event center).
type hubObserver interface {
	nodeConnected(nodeID, nodeName string)
	nodeDisconnected(nodeID, nodeName string)
	servicesChanged(nodeID, nodeName string, services json.RawMessage)
}

func (h *Hub) setObserver(o hubObserver) {
	h.mu.Lock()
	h.observer = o
	h.mu.Unlock()
}

func (h *Hub) currentObserver() hubObserver {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.observer
}

// NodeOnline reports whether the node currently has a control connection.
func (h *Hub) NodeOnline(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.nodes[id]
	return e != nil && e.conn != nil
}

func NewHub(token, statePath string, origins ...[]string) *Hub {
	h := &Hub{nodes: map[string]*nodeEntry{}, nodeEvents: map[string]chan struct{}{}, groups: map[string]string{}, nodeGroups: map[string]string{}, nodeOrders: map[string][]string{}, token: token, statePath: statePath}
	if len(origins) > 0 {
		h.allowedOrigins = append([]string(nil), origins[0]...)
	}
	h.loadState()
	h.loadNodeGroups()
	return h
}

// nodeConnectionState returns one atomic snapshot. The event channel wakes
// relay dialers as soon as this node changes state; it is never polled.
func (h *Hub) nodeConnectionState(id string) (bool, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.nodeEvents == nil {
		h.nodeEvents = make(map[string]chan struct{})
	}
	event := h.nodeEvents[id]
	if event == nil {
		event = make(chan struct{})
		h.nodeEvents[id] = event
	}
	entry := h.nodes[id]
	return entry != nil && entry.conn != nil, event
}

func (h *Hub) signalNodeConnectionLocked(id string) {
	if h.nodeEvents == nil {
		h.nodeEvents = make(map[string]chan struct{})
	}
	if event := h.nodeEvents[id]; event != nil {
		close(event)
	}
	h.nodeEvents[id] = make(chan struct{})
}

// 已上线过的节点持久化到 nodes.json，server 重启后仍保留在列表（离线态），除非手动移除
type persistedNode struct {
	Info     proto.NodeInfo  `json:"info"`
	Label    string          `json:"label,omitempty"`
	LastSeen time.Time       `json:"last_seen"`
	Services json.RawMessage `json:"services,omitempty"`
}

func (h *Hub) loadState() {
	data, err := os.ReadFile(h.statePath)
	if err != nil {
		return
	}
	var list []persistedNode
	if err := json.Unmarshal(data, &list); err != nil {
		log.Printf("读取节点列表 %s 失败: %v", h.statePath, err)
		return
	}
	for i := range list {
		p := list[i]
		h.nodes[p.Info.ID] = &nodeEntry{info: p.Info, label: p.Label, lastSeen: p.LastSeen, services: p.Services}
	}
	log.Printf("已恢复 %d 个历史节点", len(list))
}

// 调用方需持有 h.mu
func (h *Hub) saveStateLocked() {
	list := make([]persistedNode, 0, len(h.nodes))
	for _, e := range h.nodes {
		list = append(list, persistedNode{Info: e.info, Label: e.label, LastSeen: e.lastSeen, Services: e.services})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Info.Name < list[j].Info.Name })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	// Atomic: a process stopped mid-save (shutdown, upgrade) must not leave an
	// empty node list that drops every label and historical node.
	if err := securefile.WriteFile(h.statePath, data); err != nil {
		log.Printf("保存节点列表失败: %v", err)
	}
}

// RemoveNode 手动移除节点；在线节点不允许（会立即重新注册回来）
func (h *Hub) RemoveNode(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.nodes[id]
	if !ok {
		return fmt.Errorf("节点 %q 不存在", id)
	}
	if e.conn != nil {
		return fmt.Errorf("节点在线，无法移除（先在目标机器停止 agent）")
	}
	delete(h.nodes, id)
	// Keep its group metadata: nodes.json and node_groups.json are independent
	// files, and a reconnect of this stable node ID should restore its assignment.
	h.saveStateLocked()
	return nil
}

// upgraderFor 为当前 Hub 创建使用其来源白名单的 WebSocket 升级器。
func (h *Hub) upgraderFor() websocket.Upgrader {
	return websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			o := r.Header.Get("Origin")
			// Non-browser clients (including agents) do not send Origin.
			if o == "" {
				return true
			}
			return len(r.Header.Values("Origin")) == 1 && originAllowed(o, r, h.allowedOrigins)
		},
	}
}

func (h *Hub) HandleAgentWS(w http.ResponseWriter, r *http.Request) {
	secure := r.Header.Get("X-JarPilot-Auth") == "hmac-v1"
	if !secure && !validToken(r.Header.Get("X-JarPilot-Token"), h.token) {
		log.Printf("agent 接入 token 无效，来自 %s", r.RemoteAddr)
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	upgrader := h.upgraderFor()
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(32 << 20)
	if secure {
		h.handleSecureAgentWS(ws, r)
		return
	}

	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	var reg proto.Message
	if err := ws.ReadJSON(&reg); err != nil || reg.Type != proto.TypeRegister || reg.Node == nil || reg.Node.ID == "" {
		log.Printf("agent 注册消息无效，来自 %s", r.RemoteAddr)
		return
	}
	node := *reg.Node
	conn := &agentConn{
		pending: map[string]chan *proto.Message{},
		writeFn: func(m *proto.Message) error {
			_ = ws.SetWriteDeadline(time.Now().Add(controlWriteTimeout(m)))
			return ws.WriteJSON(m)
		},
		closeFn: func() { ws.Close() },
	}
	rip := r.RemoteAddr
	if host, _, e := net.SplitHostPort(rip); e == nil {
		rip = host
	}
	cleanup := h.registerConn(node, conn, rip)
	defer cleanup()

	// WS 保活 ping（TCP 正向连接靠 status 推送保活，无需此逻辑）
	stopPing := make(chan struct{})
	defer close(stopPing)
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopPing:
				return
			case <-ticker.C:
				conn.writeMu.Lock()
				_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := ws.WriteMessage(websocket.PingMessage, nil)
				conn.writeMu.Unlock()
				if err != nil {
					ws.Close()
					return
				}
			}
		}
	}()

	h.dispatchLoop(node.ID, conn, func() (*proto.Message, error) {
		_ = ws.SetReadDeadline(time.Now().Add(serverReadTimeout))
		var m proto.Message
		if err := ws.ReadJSON(&m); err != nil {
			return nil, err
		}
		return &m, nil
	})
}

// registerConn 将新连接登记进 hub（替换旧连接），返回下线清理函数
func (h *Hub) registerConn(node proto.NodeInfo, conn *agentConn, remoteIP string) func() {
	h.mu.Lock()
	if old, ok := h.nodes[node.ID]; ok && old.conn != nil {
		old.conn.closeFn()
	}
	old := h.nodes[node.ID]
	h.nodes[node.ID] = &nodeEntry{info: node, lastSeen: time.Now(), conn: conn,
		services: existingServices(old), label: existingLabel(old), remoteIP: remoteIP}
	h.finishUpgradeOnRegisterLocked(node, conn)
	h.signalNodeConnectionLocked(node.ID)
	h.appendRegisteredNodeOrderLocked(node.ID)
	h.saveStateLocked()
	h.mu.Unlock()
	stopLatency := make(chan struct{})
	if node.LatencyProbe {
		go h.measureLatencyLoop(node.ID, conn, stopLatency)
	}
	log.Printf("节点上线: %s (%s, %s/%s) 来自 %s", node.Name, node.ID, node.OS, node.Arch, remoteIP)
	if obs := h.currentObserver(); obs != nil {
		obs.nodeConnected(node.ID, h.NodeLabel(node.ID))
	}
	return func() {
		close(stopLatency)
		h.mu.Lock()
		wentOffline := false
		if e, ok := h.nodes[node.ID]; ok && e.conn == conn {
			e.conn = nil
			h.signalNodeConnectionLocked(node.ID)
			e.lastSeen = time.Now()
			e.latencyMs = nil
			e.latencyError = false
			h.saveStateLocked()
			wentOffline = true
		}
		obs := h.observer
		h.mu.Unlock()
		conn.failAllPending()
		log.Printf("节点下线: %s (%s)", node.Name, node.ID)
		if wentOffline && obs != nil {
			obs.nodeDisconnected(node.ID, h.NodeLabel(node.ID))
		}
	}
}

// measureLatencyLoop measures an application-level round trip over the same
// control connection used by service operations, for both WebSocket and TCP.
func (h *Hub) measureLatencyLoop(nodeID string, conn *agentConn, done <-chan struct{}) {
	ticker := time.NewTicker(latencyInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		default:
		}
		h.measureLatency(nodeID, conn)
		select {
		case <-done:
			return
		case <-ticker.C:
		}
	}
}

func (h *Hub) measureLatency(nodeID string, conn *agentConn) {
	started := time.Now()
	_, err := h.callConn(conn, proto.ActionPing, "", nil, latencyTimeout)
	ms := int64((time.Since(started) + time.Millisecond/2) / time.Millisecond)
	if ms < 1 {
		ms = 1
	}
	h.mu.Lock()
	if e := h.nodes[nodeID]; e != nil && e.conn == conn {
		if err == nil {
			e.latencyMs = &ms
			e.latencyError = false
		} else {
			e.latencyMs = nil
			e.latencyError = true
		}
	}
	h.mu.Unlock()
}

// dispatchLoop 读消息并处理 status/resp，直到读出错
func (h *Hub) dispatchLoop(nodeID string, conn *agentConn, readMsg func() (*proto.Message, error)) {
	// File chunks are written by their own goroutine. Written here, a chunk
	// waiting for room on a slow link would stop this loop from reading the
	// Agent's replies to everything else the page asked meanwhile.
	// A chunk waits here for the send limit, if one is set.
	type fileRequest struct {
		msg      *proto.Message
		received time.Time
	}
	fileRequests := make(chan fileRequest, 64)
	fileWriterDone := make(chan struct{})
	stopFiles := make(chan struct{})
	stopped := func() bool {
		select {
		case <-stopFiles:
			return true
		default:
			return false
		}
	}
	// One chunk at a time is read, waits for the limit and is sent, also when
	// requests held through a pause are all let go at once.
	var sendMu sync.Mutex
	// answer returns false when the connection can send no more.
	answer := func(request fileRequest) bool {
		sendMu.Lock()
		defer sendMu.Unlock()
		reply, paused := conn.answerFileRequest(request.msg)
		// A paused reply carries no data and takes nothing from the limit.
		if limit := h.fileSendLimit.Load(); limit != nil && reply.OK && !paused {
			if stopped() {
				return false
			}
			if !limit.waitUntil(stopFiles, len(reply.Data)+fileChunkMessageOverhead, request.received.Add(fileRequestStale)) {
				return !stopped() // or the Agent has given up on this chunk
			}
		}
		if err := conn.send(reply); err != nil {
			if conn.closeFn != nil {
				conn.closeFn()
			}
			return false
		}
		return true
	}
	// Requests of older Agents wait out a pause here, each on its own: the
	// writer goes on with the other files on this connection.
	var held sync.WaitGroup
	hold := func(request fileRequest, resumed <-chan struct{}) {
		defer held.Done()
		for resumed != nil {
			select {
			case <-resumed:
			case <-stopFiles:
				return
			}
			resumed = conn.fileRequestHeld(request.msg)
		}
		if time.Since(request.received) >= fileRequestStale {
			return // the Agent asks for this chunk again, or already has
		}
		if !stopped() {
			answer(request)
		}
	}
	go func() {
		defer close(fileWriterDone)
		for request := range fileRequests {
			if resumed := conn.fileRequestHeld(request.msg); resumed != nil {
				held.Add(1)
				go hold(request, resumed)
				continue
			}
			if !answer(request) {
				for range fileRequests {
				}
				return
			}
		}
	}()
	defer func() {
		close(stopFiles)
		close(fileRequests)
		<-fileWriterDone
		held.Wait()
	}()
	for {
		msg, err := readMsg()
		if err != nil {
			return
		}
		switch msg.Type {
		case proto.TypeFileRequest:
			fileRequests <- fileRequest{msg: msg, received: time.Now()}
		case proto.TypeStatus:
			h.mu.Lock()
			if e, ok := h.nodes[nodeID]; ok {
				e.services = msg.Services
				e.lastSeen = time.Now()
			}
			obs := h.observer
			h.mu.Unlock()
			if obs != nil {
				obs.servicesChanged(nodeID, h.NodeLabel(nodeID), msg.Services)
			}
		case proto.TypeResp:
			conn.pendingMu.Lock()
			ch, ok := conn.pending[msg.ID]
			if ok {
				delete(conn.pending, msg.ID)
			}
			conn.pendingMu.Unlock()
			if ok {
				m := *msg
				ch <- &m
			}
		}
	}
}

func existingServices(e *nodeEntry) json.RawMessage {
	if e == nil {
		return nil
	}
	return e.services
}

func nodeIP(e *nodeEntry) string {
	// 优先控制端实际观察到的来源 IP（跨机部署即对方真实局域网 IP），回退 agent 自报
	if e.remoteIP != "" && e.remoteIP != "127.0.0.1" && e.remoteIP != "::1" {
		return e.remoteIP
	}
	if e.info.IP != "" {
		return e.info.IP
	}
	return e.remoteIP
}

func existingLabel(e *nodeEntry) string {
	if e == nil {
		return ""
	}
	return e.label
}

// SetNodeLabel 设置节点中文名/备注（空串清除）
func (h *Hub) SetNodeLabel(id, label string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.nodes[id]
	if !ok {
		return fmt.Errorf("节点 %q 不存在", id)
	}
	e.label = label
	h.saveStateLocked()
	return nil
}

func (c *agentConn) failAllPending() {
	c.closeFiles()
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	c.closed = true
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
}

func (h *Hub) Nodes() []NodeView {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]NodeView, 0, len(h.nodes))
	for _, e := range h.nodes {
		out = append(out, NodeView{
			ID: e.info.ID, Name: e.info.Name, Label: e.label, GroupID: h.nodeGroups[e.info.ID], OS: e.info.OS, Arch: e.info.Arch,
			Version: e.info.Version, DataDir: e.info.DataDir, IP: nodeIP(e),
			Online: e.conn != nil, LastSeen: e.lastSeen, Services: e.services,
			PreserveUpgrade: e.info.PreserveUpgrade, AgentCompressedUpgrade: e.info.AgentCompressedUpgrade, ExistingServices: e.info.ExistingServices, ManagedProcesses: e.info.ManagedProcesses, StartDependencies: e.info.StartDependencies, WebBackups: e.info.WebBackups, WebDirectorySync: e.info.WebDirectorySync, WebDirNotes: e.info.WebDirNotes, WebRollback: e.info.WebRollback, BackupDelete: e.info.BackupDelete, BackupNotes: e.info.BackupNotes, DBData: e.info.DBData, DBDataV2: e.info.DBDataV2, SQLBatch: e.info.SQLBatch, MachineReboot: e.info.MachineReboot, RebootControl: e.info.RebootControl, FileManage: e.info.FileManage, FileDownload: e.info.FileDownload, FrontendOnly: e.info.FrontendOnly, NginxDirManage: e.info.NginxDirManage, NginxFileRename: e.info.NginxFileRename, NginxInstall: e.info.NginxInstall, ProxyAutoRestart: e.info.ProxyAutoRestart,
			LatencyProbe: e.info.LatencyProbe, LatencyMs: e.latencyMs, LatencyError: e.latencyError, JarPreflight: e.info.JarPreflight, SafeDeploy: e.info.SafeDeploy, NacosInstall: e.info.NacosInstall, TomcatInstall: e.info.TomcatInstall, NacosManage: e.info.NacosManage, BinaryServiceInstall: e.info.BinaryServiceInstall, BinaryPackages: e.info.BinaryPackages, NacosMode: e.info.NacosMode, NacosDatabase: e.info.NacosDatabase, DBTypes: e.info.DBTypes, RemoveFiles: e.info.RemoveFiles, DiskMount: e.info.DiskMount, SystemPackages: e.info.SystemPackages, ServiceConsole: e.info.ServiceConsole, CrestConsole: e.info.CrestConsole, CrestDiscovery: e.info.CrestDiscovery, JdkCertImport: e.info.JdkCertImport, JdkRegister: e.info.JdkRegister, MachineEnv: e.info.MachineEnv, SystemTime: e.info.SystemTime, TerminalExec: e.info.TerminalExec, TerminalStream: e.info.TerminalStream, Containers: e.info.Containers, MachineFiles: e.info.MachineFiles, MachineFileAdvanced: e.info.MachineFileAdvanced, MachineFileMkdir: e.info.MachineFileMkdir, MachineWebProxy: e.info.MachineWebProxy, AgentUpgrading: h.upgradingNodes[e.info.ID] != nil, EncryptedControl: e.info.EncryptedControl, TransferPause: e.info.TransferPause, ResourceTune: e.info.ResourceTune, ServiceUpdateTimes: e.info.ServiceUpdateTimes,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	h.applyNodeOrderLocked(out)
	return out
}

// NodeLabel 返回节点显示名（中文名优先），未知节点返回 id 前缀
// NodeOS 返回节点操作系统（windows/linux/darwin），未知返回空
func (h *Hub) NodeOS(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e, ok := h.nodes[id]; ok {
		return e.info.OS
	}
	return ""
}

func (h *Hub) NodeLabel(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e, ok := h.nodes[id]; ok {
		if e.label != "" {
			return e.label
		}
		return e.info.Name
	}
	if len(id) > 6 {
		return id[:6]
	}
	return id
}

// RefreshServices 变更操作后立即拉取节点最新状态刷新缓存，
// 面板无需等待下一次 10s 心跳推送
func (h *Hub) RefreshServices(nodeID string) {
	_, _ = h.FetchServices(nodeID)
}

// FetchServices reads current Agent state and updates the matching connection's
// cached node view so a manual refresh does not revert on the next list read.
func (h *Hub) FetchServices(nodeID string) (json.RawMessage, error) {
	h.mu.Lock()
	e := h.nodes[nodeID]
	var conn *agentConn
	if e != nil {
		conn = e.conn
	}
	h.mu.Unlock()
	if e == nil {
		return nil, fmt.Errorf("节点 %q 不存在", nodeID)
	}
	if conn == nil {
		return nil, fmt.Errorf("节点 %q 当前离线", nodeID)
	}
	data, err := h.callConn(conn, proto.ActionList, "", nil, rpcTimeout)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	if e := h.nodes[nodeID]; e != nil && e.conn == conn {
		e.services = data
		e.lastSeen = time.Now()
	}
	h.mu.Unlock()
	return data, nil
}

// Call 向指定节点发起远程操作并等待结果
func (h *Hub) Call(nodeID, action, name string, payload any) (json.RawMessage, error) {
	return h.CallT(nodeID, action, name, payload, rpcTimeout)
}

// CallT 同 Call，可指定超时（jar 分发等耗时操作用）
func (h *Hub) CallT(nodeID, action, name string, payload any, timeout time.Duration) (json.RawMessage, error) {
	if trackedNodeMutation(action) {
		release, err := h.beginNodeMutation(nodeID)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	h.mu.Lock()
	e, ok := h.nodes[nodeID]
	var conn *agentConn
	if ok {
		conn = e.conn
	}
	h.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("节点 %q 不存在", nodeID)
	}
	if conn == nil {
		return nil, fmt.Errorf("节点 %q 当前离线", nodeID)
	}
	return h.callConn(conn, action, name, payload, timeout)
}

// callConn pins a file operation to the connection that owns its transfer grant.
func (h *Hub) callConn(conn *agentConn, action, name string, payload any, timeout time.Duration) (json.RawMessage, error) {
	return h.callConnCancel(conn, action, name, payload, timeout, nil)
}

func (h *Hub) callConnCancel(conn *agentConn, action, name string, payload any, timeout time.Duration, cancelled <-chan struct{}) (json.RawMessage, error) {
	return h.callConnTransfer(conn, action, name, payload, timeout, cancelled, nil)
}

// callConnTransfer is callConnCancel for a call whose file distribution can be
// paused: the time spent paused does not count against timeout. pause returns
// a channel that closes when the pause going on now ends (nil when there is
// none), and how long the call has been paused in all.
func (h *Hub) callConnTransfer(conn *agentConn, action, name string, payload any, timeout time.Duration, cancelled <-chan struct{}, pause func() (<-chan struct{}, time.Duration)) (json.RawMessage, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	id := fmt.Sprintf("%d", atomic.AddUint64(&h.seq, 1))
	ch := make(chan *proto.Message, 1)
	conn.pendingMu.Lock()
	if conn.closed {
		conn.pendingMu.Unlock()
		return nil, fmt.Errorf("节点连接已断开")
	}
	conn.pending[id] = ch
	conn.pendingMu.Unlock()

	cleanup := func() {
		conn.pendingMu.Lock()
		delete(conn.pending, id)
		conn.pendingMu.Unlock()
	}

	if err := conn.send(&proto.Message{Type: proto.TypeReq, ID: id, Action: action, Name: name, Payload: raw}); err != nil {
		cleanup()
		return nil, fmt.Errorf("发送失败: %w", err)
	}
	baseDeadline := time.Now().Add(timeout)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var resumed <-chan struct{} // set once the time is up during a pause
	for {
		select {
		case resp, ok := <-ch:
			if !ok {
				return nil, fmt.Errorf("节点连接已断开")
			}
			if !resp.OK {
				return nil, fmt.Errorf("%s", resp.Error)
			}
			return resp.Data, nil
		case <-cancelled:
			cleanup()
			return nil, errOperationCancelled
		case <-timer.C:
		case <-resumed:
		}
		// The timer has run out, or a pause that outlasted it has ended.
		var paused time.Duration
		if pause != nil {
			if resumed, paused = pause(); resumed != nil {
				continue
			}
		}
		remaining := time.Until(baseDeadline.Add(paused))
		if remaining <= 0 {
			cleanup()
			return nil, fmt.Errorf("等待节点响应超时")
		}
		timer.Reset(remaining)
	}
}
