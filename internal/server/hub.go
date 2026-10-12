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
)

const (
	serverReadTimeout = 75 * time.Second
	pingInterval      = 25 * time.Second
	rpcTimeout        = 30 * time.Second
)

type nodeEntry struct {
	info     proto.NodeInfo
	label    string // 中文名/备注，控制端维护
	remoteIP string // 连入时观察到的来源 IP（agent 未上报 IP 时兜底）
	lastSeen time.Time
	services json.RawMessage
	conn     *agentConn // nil = 离线
}

// agentConn 抽象一条已建立的控制连接（反向 WS 或正向 TCP 皆可），
// 用函数式读写解耦具体传输
type agentConn struct {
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
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Label            string          `json:"label,omitempty"`
	GroupID          string          `json:"group_id"`
	OS               string          `json:"os"`
	Arch             string          `json:"arch"`
	Version          string          `json:"version"`
	DataDir          string          `json:"data_dir"`
	IP               string          `json:"ip,omitempty"`
	Online           bool            `json:"online"`
	LastSeen         time.Time       `json:"last_seen"`
	Services         json.RawMessage `json:"services"`
	PreserveUpgrade  bool            `json:"preserve_upgrade,omitempty"`
	ExistingServices bool            `json:"existing_services,omitempty"`
	WebBackups       bool            `json:"web_backups,omitempty"`
	BackupDelete     bool            `json:"backup_delete,omitempty"`
}

type Hub struct {
	mu             sync.Mutex
	nodes          map[string]*nodeEntry
	groups         map[string]string   // Controller-owned group ID -> display name.
	nodeGroups     map[string]string   // Includes hidden historical node assignments.
	nodeOrders     map[string][]string // Group ID -> manually ordered stable node IDs.
	groupOrder     []string            // Custom group IDs; empty means name order, root is implicit.
	groupStatePath string
	groupLoadErr   error
	token          string
	statePath      string
	allowedOrigins []string
	seq            uint64
}

func NewHub(token, statePath string, origins ...[]string) *Hub {
	h := &Hub{nodes: map[string]*nodeEntry{}, groups: map[string]string{}, nodeGroups: map[string]string{}, nodeOrders: map[string][]string{}, token: token, statePath: statePath}
	if len(origins) > 0 {
		h.allowedOrigins = append([]string(nil), origins[0]...)
	}
	h.loadState()
	h.loadNodeGroups()
	return h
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
	if err := os.WriteFile(h.statePath, data, 0o644); err != nil {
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
	if !validToken(r.Header.Get("X-JarPilot-Token"), h.token) {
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
			_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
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
	h.appendRegisteredNodeOrderLocked(node.ID)
	h.saveStateLocked()
	h.mu.Unlock()
	log.Printf("节点上线: %s (%s, %s/%s) 来自 %s", node.Name, node.ID, node.OS, node.Arch, remoteIP)
	return func() {
		h.mu.Lock()
		if e, ok := h.nodes[node.ID]; ok && e.conn == conn {
			e.conn = nil
			e.lastSeen = time.Now()
			h.saveStateLocked()
		}
		h.mu.Unlock()
		conn.failAllPending()
		log.Printf("节点下线: %s (%s)", node.Name, node.ID)
	}
}

// dispatchLoop 读消息并处理 status/resp，直到读出错
func (h *Hub) dispatchLoop(nodeID string, conn *agentConn, readMsg func() (*proto.Message, error)) {
	for {
		msg, err := readMsg()
		if err != nil {
			return
		}
		switch msg.Type {
		case proto.TypeFileRequest:
			if err := conn.send(conn.fileResponse(msg)); err != nil {
				return
			}
		case proto.TypeStatus:
			h.mu.Lock()
			if e, ok := h.nodes[nodeID]; ok {
				e.services = msg.Services
				e.lastSeen = time.Now()
			}
			h.mu.Unlock()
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
			PreserveUpgrade: e.info.PreserveUpgrade, ExistingServices: e.info.ExistingServices, WebBackups: e.info.WebBackups, BackupDelete: e.info.BackupDelete,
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
	data, err := h.Call(nodeID, proto.ActionList, "", nil)
	if err != nil {
		return
	}
	h.mu.Lock()
	if e, ok := h.nodes[nodeID]; ok {
		e.services = data
		e.lastSeen = time.Now()
	}
	h.mu.Unlock()
}

// Call 向指定节点发起远程操作并等待结果
func (h *Hub) Call(nodeID, action, name string, payload any) (json.RawMessage, error) {
	return h.CallT(nodeID, action, name, payload, rpcTimeout)
}

// CallT 同 Call，可指定超时（jar 分发等耗时操作用）
func (h *Hub) CallT(nodeID, action, name string, payload any, timeout time.Duration) (json.RawMessage, error) {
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
	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("节点连接已断开")
		}
		if !resp.OK {
			return nil, fmt.Errorf("%s", resp.Error)
		}
		return resp.Data, nil
	case <-time.After(timeout):
		cleanup()
		return nil, fmt.Errorf("等待节点响应超时")
	}
}
