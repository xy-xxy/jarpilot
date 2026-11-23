package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	databaseProxyIdle            = 10 * time.Minute
	databaseProxyLifetime        = 2 * time.Hour
	databaseProxyMaxClients      = 64
	databaseProxyMaxSessions     = 16
	databaseProxyMaxTotalClients = 192
)

type databaseProxyView struct {
	ID          string    `json:"id"`
	NodeID      string    `json:"node_id"`
	Connection  string    `json:"connection"`
	Port        int       `json:"port"`
	Allowed     []string  `json:"allowed"`
	StartedAt   time.Time `json:"started_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	IdleSeconds int       `json:"idle_seconds"`
	Clients     int       `json:"clients"`
}

type databaseProxySession struct {
	view         databaseProxyView
	listener     net.Listener
	clients      map[net.Conn]struct{}
	lastActivity time.Time
	idleTimer    *time.Timer
	maxTimer     *time.Timer
}

type databaseProxyManager struct {
	mu            sync.Mutex
	hub           *Hub
	sessions      map[string]*databaseProxySession
	lastPorts     map[string]int
	activeClients int
	closed        bool
}

func newDatabaseProxyManager(h *Hub) *databaseProxyManager {
	return &databaseProxyManager{hub: h, sessions: make(map[string]*databaseProxySession), lastPorts: make(map[string]int)}
}

func normalizeProxyAllow(raw []string) ([]string, error) {
	if len(raw) == 0 || len(raw) > 32 {
		return nil, fmt.Errorf("请填写 1 至 32 个来源 IP 或 CIDR 网段")
	}
	result := make([]string, 0, len(raw))
	seen := make(map[string]bool)
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		ip := net.ParseIP(entry)
		if ip != nil {
			entry = ip.String()
		} else {
			_, cidr, err := net.ParseCIDR(entry)
			if err != nil {
				return nil, fmt.Errorf("来源地址 %q 无效", entry)
			}
			if cidr.String() == "0.0.0.0/0" || cidr.String() == "::/0" {
				return nil, fmt.Errorf("不能允许所有来源，请指定局域网 IP 或网段")
			}
			entry = cidr.String()
		}
		if !seen[entry] {
			seen[entry] = true
			result = append(result, entry)
		}
	}
	return result, nil
}

func proxySourceAllowed(remote string, allow []string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, rule := range allow {
		if allowed := net.ParseIP(rule); allowed != nil && allowed.Equal(ip) {
			return true
		}
		if _, cidr, err := net.ParseCIDR(rule); err == nil && cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func (m *databaseProxyManager) Start(nodeID, connection string, allow []string) (databaseProxyView, error) {
	validated, err := normalizeProxyAllow(allow)
	if err != nil {
		return databaseProxyView{}, err
	}
	if nodeID == "" || connection == "" || strings.ContainsAny(connection, "/\\") {
		return databaseProxyView{}, fmt.Errorf("机器或数据库连接无效")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return databaseProxyView{}, fmt.Errorf("控制端正在关闭")
	}
	if len(m.sessions) >= databaseProxyMaxSessions {
		return databaseProxyView{}, fmt.Errorf("同时最多开启 16 条数据库代理")
	}
	for _, existing := range m.sessions {
		if existing.view.NodeID == nodeID && existing.view.Connection == connection {
			return databaseProxyView{}, fmt.Errorf("该数据库连接已有代理，请先关闭")
		}
	}
	var listener net.Listener
	var port int
	key := nodeID + "\x00" + connection
	for attempt := 0; attempt < 8; attempt++ {
		listener, err = net.Listen("tcp", "0.0.0.0:0")
		if err != nil {
			return databaseProxyView{}, err
		}
		port = listener.Addr().(*net.TCPAddr).Port
		if port != m.lastPorts[key] {
			break
		}
		_ = listener.Close()
		listener = nil
	}
	if listener == nil {
		return databaseProxyView{}, fmt.Errorf("无法分配新的代理端口")
	}
	var token [16]byte
	if _, err = rand.Read(token[:]); err != nil {
		_ = listener.Close()
		return databaseProxyView{}, err
	}
	now := time.Now()
	s := &databaseProxySession{view: databaseProxyView{ID: hex.EncodeToString(token[:]), NodeID: nodeID, Connection: connection, Port: port, Allowed: validated, StartedAt: now, ExpiresAt: now.Add(databaseProxyLifetime)}, listener: listener, clients: make(map[net.Conn]struct{}), lastActivity: now}
	s.idleTimer = time.AfterFunc(databaseProxyIdle, func() { m.expireIdle(s) })
	s.maxTimer = time.AfterFunc(databaseProxyLifetime, func() { m.stopSession(s) })
	m.sessions[s.view.ID] = s
	m.lastPorts[key] = port
	go m.serve(s)
	return s.view, nil
}

func (m *databaseProxyManager) expireIdle(s *databaseProxySession) {
	m.mu.Lock()
	if m.sessions[s.view.ID] != s {
		m.mu.Unlock()
		return
	}
	remaining := databaseProxyIdle - time.Since(s.lastActivity)
	if remaining > 0 {
		s.idleTimer.Reset(remaining)
		m.mu.Unlock()
		return
	}
	m.stopLocked(s)
	m.mu.Unlock()
}
func (m *databaseProxyManager) touch(s *databaseProxySession) {
	m.mu.Lock()
	if m.sessions[s.view.ID] == s {
		s.lastActivity = time.Now()
		s.idleTimer.Reset(databaseProxyIdle)
	}
	m.mu.Unlock()
}
func (m *databaseProxyManager) stopLocked(s *databaseProxySession) {
	if m.sessions[s.view.ID] != s {
		return
	}
	delete(m.sessions, s.view.ID)
	s.idleTimer.Stop()
	s.maxTimer.Stop()
	_ = s.listener.Close()
	for client := range s.clients {
		_ = client.Close()
	}
}
func (m *databaseProxyManager) stopSession(s *databaseProxySession) {
	m.mu.Lock()
	m.stopLocked(s)
	m.mu.Unlock()
}
func (m *databaseProxyManager) Stop(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil {
		return false
	}
	m.stopLocked(s)
	return true
}
func (m *databaseProxyManager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, s := range m.sessions {
		m.stopLocked(s)
	}
	m.mu.Unlock()
}
func (m *databaseProxyManager) Status() []databaseProxyView {
	m.mu.Lock()
	defer m.mu.Unlock()
	views := make([]databaseProxyView, 0, len(m.sessions))
	for _, s := range m.sessions {
		view := s.view
		view.Allowed = append([]string(nil), view.Allowed...)
		view.Clients = len(s.clients)
		view.IdleSeconds = int((databaseProxyIdle - time.Since(s.lastActivity)).Seconds())
		if view.IdleSeconds < 0 {
			view.IdleSeconds = 0
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].StartedAt.Before(views[j].StartedAt) })
	return views
}
func (m *databaseProxyManager) serve(s *databaseProxySession) {
	for {
		client, err := s.listener.Accept()
		if err != nil {
			return
		}
		if !proxySourceAllowed(client.RemoteAddr().String(), s.view.Allowed) {
			_ = client.Close()
			continue
		}
		m.mu.Lock()
		if m.sessions[s.view.ID] != s || len(s.clients) >= databaseProxyMaxClients || m.activeClients >= databaseProxyMaxTotalClients {
			m.mu.Unlock()
			_ = client.Close()
			continue
		}
		s.clients[client] = struct{}{}
		m.activeClients++
		m.mu.Unlock()
		go m.forward(s, client)
	}
}
func (m *databaseProxyManager) forward(s *databaseProxySession, client net.Conn) {
	defer func() { _ = client.Close(); m.mu.Lock(); delete(s.clients, client); m.activeClients--; m.mu.Unlock() }()
	remote, err := newDatabaseProxyConn(m.hub, s.view.NodeID, s.view.Connection)
	if err != nil {
		log.Printf("数据库代理 %s/%s 建立 Agent 连接失败: %v", s.view.NodeID, s.view.Connection, err)
		return
	}
	defer remote.Close()
	var once sync.Once
	copyBytes := func(dst io.Writer, src io.Reader) {
		buf := make([]byte, 64*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				written, werr := dst.Write(buf[:n])
				if written > 0 {
					m.touch(s)
				}
				if werr != nil || written != n {
					if werr != nil && !errors.Is(werr, net.ErrClosed) && !errors.Is(werr, io.EOF) {
						log.Printf("数据库代理 %s/%s 转发写入中断: %v", s.view.NodeID, s.view.Connection, werr)
					}
					break
				}
			}
			if err != nil {
				if !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) {
					log.Printf("数据库代理 %s/%s 转发读取中断: %v", s.view.NodeID, s.view.Connection, err)
				}
				break
			}
		}
		once.Do(func() { _ = client.Close(); _ = remote.Close() })
	}
	go copyBytes(remote, client)
	copyBytes(client, remote)
}
