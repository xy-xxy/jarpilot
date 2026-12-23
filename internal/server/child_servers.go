package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jarpilot/internal/securefile"
	"jarpilot/internal/version"
)

// A child controller is another JarPilot server whose machines this server
// lists and operates on by forwarding API calls with a stored child account.
// Its machines appear here as "<child id>~<child node id>"; "~" never occurs
// in an Agent-generated node ID and needs no URL escaping, and a grandchild's
// machine nests naturally as "<child id>~<grandchild id>~<node id>".
const (
	childNodeSeparator   = "~"
	childPollInterval    = 3 * time.Second
	childPollTimeout     = 20 * time.Second
	childGroupsInterval  = 30 * time.Second
	childOfflineAlert    = 60 * time.Second
	maxChildServers      = 64
	maxChildNodesPayload = 64 << 20

	// childBusyWindow is how long after a successful read of a child's list a
	// read that runs out of time keeps the machines it listed. On a slow line
	// the read can wait behind other traffic, or the list itself can take
	// longer than one read allows, while the child is still there.
	childBusyWindow = 30 * time.Second
)

var (
	childIDRe  = regexp.MustCompile(`^[a-f0-9]{8}$`)
	serverIDRe = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

type childServerConfig struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	URL            string    `json:"url"`
	Username       string    `json:"username"`
	Password       string    `json:"password"`
	CAPEM          string    `json:"ca_pem,omitempty"`
	KeyFingerprint string    `json:"key_fingerprint,omitempty"`
	Created        time.Time `json:"created"`
}

type childServerFile struct {
	Children []childServerConfig `json:"children"`
}

// childServerView is what the API shows; it never includes the password.
type childServerView struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	Username       string     `json:"username"`
	HasCA          bool       `json:"has_ca"`
	KeyFingerprint string     `json:"key_fingerprint,omitempty"`
	Online         bool       `json:"online"`
	Error          string     `json:"error,omitempty"`
	KeyChanged     bool       `json:"key_changed,omitempty"`
	LastOK         *time.Time `json:"last_ok,omitempty"`
	Nodes          int        `json:"nodes"`
	OnlineNodes    int        `json:"online_nodes"`
	Version        string     `json:"version,omitempty"`
	ServerID       string     `json:"server_id,omitempty"`
	LatencyMs      *int64     `json:"latency_ms,omitempty"`
	// The stored account's role on the child; only "admin" may upgrade it.
	AccountRole     string `json:"account_role,omitempty"`
	AccountRoleName string `json:"account_role_name,omitempty"`
}

// childNodeInfo is attached to every machine of a child controller.
type childNodeInfo struct {
	ID           string   `json:"id"`                      // top-level child as configured here
	Name         string   `json:"name"`                    // its display name here
	Path         []string `json:"path"`                    // child names from here down to the owner
	Chain        []string `json:"chain,omitempty"`         // server IDs along Path, for loop detection
	Group        string   `json:"group,omitempty"`         // group name on the owning controller
	ServerOnline bool     `json:"server_online"`           // whether this controller reaches the child now
	OwnerVersion string   `json:"owner_version,omitempty"` // owning controller version when known
}

type childState struct {
	cfg    childServerConfig
	client *childClient
	cancel context.CancelFunc
	wake   chan struct{}

	nodes      []map[string]json.RawMessage // as returned by the child
	groups     map[string]string            // child group ID -> name
	groupsAt   time.Time
	online     bool
	err        string
	keyChanged bool
	lastOK     time.Time
	failSince  time.Time
	alerted    bool
	readSeq    uint64 // refreshes started
	appliedSeq uint64 // newest refresh applied
	version    string
	serverID   string
	latency    *int64
	// transfers counts uploads to and downloads from the child in progress.
	// They can fill a slow line for minutes, and a read of the list that runs
	// out of time meanwhile does not mean the child is gone.
	transfers atomic.Int32
}

// transfer marks an upload to or a download from the child as running until
// the returned function is called.
func (s *childState) transfer() func() {
	s.transfers.Add(1)
	return func() { s.transfers.Add(-1) }
}

type childManager struct {
	api     *apiServer
	path    string
	dataDir string

	idOnce   sync.Once
	serverID string

	mu       sync.Mutex
	items    map[string]*childState
	order    []string
	loadErr  error
	started  bool
	stopped  bool
	saveMu   sync.Mutex
	observer func(id, name string, reachable bool, message string)
	relays   *childRelays

	// Zero means childPollTimeout and childBusyWindow; tests shorten them.
	pollTimeout time.Duration
	busyWindow  time.Duration
}

func newChildManager(a *apiServer, dataDir string) *childManager {
	m := &childManager{api: a, dataDir: dataDir, path: filepath.Join(dataDir, "children.json"), items: map[string]*childState{}}
	data, err := securefile.ReadFile(m.path)
	if err != nil && !os.IsNotExist(err) {
		m.loadErr = err
		log.Printf("读取下级控制端配置失败: %v", err)
		return m
	}
	if err == nil {
		var file childServerFile
		if err := json.Unmarshal(data, &file); err != nil {
			m.loadErr = err
			log.Printf("下级控制端配置格式无效: %v", err)
			return m
		}
		for _, cfg := range file.Children {
			if !childIDRe.MatchString(cfg.ID) || m.items[cfg.ID] != nil {
				continue
			}
			state, err := m.newState(cfg)
			if err != nil {
				log.Printf("下级控制端 %s 配置无效: %v", cfg.Name, err)
				state = &childState{cfg: cfg, err: err.Error(), wake: make(chan struct{}, 1)}
			}
			m.items[cfg.ID] = state
			m.order = append(m.order, cfg.ID)
		}
	}
	return m
}

// id returns this controller's stable identity, used only to stop two
// controllers that list each other from nesting machines endlessly. It is
// created on first use and deliberately left out of backups.
func (m *childManager) id() string {
	if m == nil {
		return ""
	}
	m.idOnce.Do(func() {
		path := filepath.Join(m.dataDir, "server-id")
		if m.dataDir != "" {
			if data, err := os.ReadFile(path); err == nil {
				if id := strings.TrimSpace(string(data)); serverIDRe.MatchString(id) {
					m.serverID = id
					return
				}
			}
		}
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return
		}
		m.serverID = hex.EncodeToString(b[:])
		if m.dataDir == "" {
			return
		}
		if err := os.MkdirAll(m.dataDir, 0o700); err == nil {
			if err := securefile.WriteFile(path, []byte(m.serverID+"\n")); err != nil {
				log.Printf("保存控制端标识失败: %v", err)
			}
		}
	})
	return m.serverID
}

func (m *childManager) newState(cfg childServerConfig) (*childState, error) {
	base, err := parseChildURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	httpClient, err := newChildHTTPClient(cfg.CAPEM)
	if err != nil {
		return nil, err
	}
	state := &childState{cfg: cfg, wake: make(chan struct{}, 1)}
	id := cfg.ID
	state.client = &childClient{base: base, username: cfg.Username, password: cfg.Password, pinned: cfg.KeyFingerprint, http: httpClient,
		onLearnKey: func(fingerprint string) { m.learnKey(id, fingerprint) }}
	return state, nil
}

func (m *childManager) learnKey(id, fingerprint string) {
	m.mu.Lock()
	state := m.items[id]
	if state == nil || state.cfg.KeyFingerprint != "" {
		m.mu.Unlock()
		return
	}
	state.cfg.KeyFingerprint = fingerprint
	m.mu.Unlock()
	if err := m.save(); err != nil {
		log.Printf("保存下级控制端公钥指纹失败: %v", err)
	}
}

func (m *childManager) save() error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	m.mu.Lock()
	if m.loadErr != nil {
		err := m.loadErr
		m.mu.Unlock()
		// Saving now would drop every child that failed to load.
		return fmt.Errorf("下级控制端配置 children.json 读取失败（%v），请修复后重启控制端", err)
	}
	file := childServerFile{Children: make([]childServerConfig, 0, len(m.order))}
	for _, id := range m.order {
		if state := m.items[id]; state != nil {
			file.Children = append(file.Children, state.cfg)
		}
	}
	m.mu.Unlock()
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	return securefile.WriteFile(m.path, data)
}

// start launches one poller per child; later additions start their own.
func (m *childManager) start(stop <-chan struct{}) {
	m.mu.Lock()
	m.started = true
	for _, id := range m.order {
		m.startLocked(m.items[id])
	}
	m.mu.Unlock()
	go func() {
		<-stop
		m.mu.Lock()
		m.stopped = true
		for _, state := range m.items {
			if state.cancel != nil {
				state.cancel()
			}
		}
		relays := m.relays
		m.mu.Unlock()
		relays.closeAll()
	}()
}

func (m *childManager) startLocked(state *childState) {
	if !m.started || m.stopped || state == nil || state.client == nil || state.cancel != nil || m.items[state.cfg.ID] != state {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	state.cancel = cancel
	go m.poll(ctx, state)
}

func (m *childManager) poll(ctx context.Context, state *childState) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-state.wake:
		}
		m.refresh(ctx, state)
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(childPollInterval)
	}
}

// refresh reads the child's machine list once.
func (m *childManager) refresh(ctx context.Context, state *childState) {
	timeout := m.pollTimeout
	if timeout <= 0 {
		timeout = childPollTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	m.mu.Lock()
	state.readSeq++
	seq := state.readSeq
	m.mu.Unlock()
	started := time.Now()
	var nodes []map[string]json.RawMessage
	header, err := state.client.getJSON(reqCtx, "/api/nodes", maxChildNodesPayload, &nodes)
	if ctx.Err() != nil {
		return
	}
	elapsed := time.Since(started).Milliseconds()
	var groups map[string]string
	m.mu.Lock()
	needGroups := err == nil && time.Since(state.groupsAt) > childGroupsInterval
	m.mu.Unlock()
	if needGroups {
		var out struct {
			Groups []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"groups"`
		}
		if _, groupErr := state.client.getJSON(reqCtx, "/api/node-groups", 4<<20, &out); groupErr == nil {
			groups = make(map[string]string, len(out.Groups))
			for _, group := range out.Groups {
				groups[group.ID] = group.Name
			}
		} else {
			groups = map[string]string{}
		}
	}
	m.mu.Lock()
	if m.items[state.cfg.ID] != state || seq < state.appliedSeq {
		m.mu.Unlock()
		return // removed, or a newer read already answered
	}
	state.appliedSeq = seq
	if err != nil && state.online && childTimedOut(err) && (state.transfers.Load() > 0 || time.Since(state.lastOK) < m.busyWindowOrDefault()) {
		// The line is busy, not down: keep the machines last listed instead
		// of showing every one of them offline. Refusals and errors the
		// child answers with are reported at once below.
		m.mu.Unlock()
		return
	}
	var notify func()
	if err != nil {
		state.online = false
		state.err = err.Error()
		state.keyChanged = errors.Is(err, errChildKeyChanged)
		state.latency = nil
		if state.failSince.IsZero() {
			state.failSince = time.Now()
		}
		if !state.alerted && time.Since(state.failSince) >= childOfflineAlert && m.observer != nil {
			state.alerted = true
			observer, id, name, message := m.observer, state.cfg.ID, state.cfg.Name, state.err
			notify = func() { observer(id, name, false, message) }
		}
	} else {
		state.online, state.err, state.keyChanged = true, "", false
		state.nodes = nodes
		state.lastOK = time.Now()
		state.failSince = time.Time{}
		state.latency = &elapsed
		if header != nil {
			if version := header.Get("X-JarPilot-Server-Version"); version != "" && len(version) <= 64 {
				state.version = version
			}
			if id := header.Get("X-JarPilot-Server-ID"); serverIDRe.MatchString(id) {
				state.serverID = id
			}
		}
		if groups != nil {
			state.groups, state.groupsAt = groups, time.Now()
		}
		if state.alerted && m.observer != nil {
			state.alerted = false
			observer, id, name := m.observer, state.cfg.ID, state.cfg.Name
			notify = func() { observer(id, name, true, "") }
		}
	}
	m.mu.Unlock()
	if notify != nil {
		notify()
	}
}

func (m *childManager) busyWindowOrDefault() time.Duration {
	if m.busyWindow > 0 {
		return m.busyWindow
	}
	return childBusyWindow
}

// childTimedOut reports a request to a child that ran out of time, as opposed
// to one refused or answered with an error.
func childTimedOut(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// split resolves a node ID to its child and the child's own node ID.
func (m *childManager) split(nodeID string) (*childState, string, bool) {
	if m == nil {
		return nil, "", false
	}
	index := strings.Index(nodeID, childNodeSeparator)
	if index <= 0 || index == len(nodeID)-1 {
		return nil, "", false
	}
	m.mu.Lock()
	state := m.items[nodeID[:index]]
	m.mu.Unlock()
	if state == nil {
		return nil, "", false
	}
	return state, nodeID[index+1:], true
}

func (m *childManager) get(id string) *childState {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.items[id]
}

// online reports whether the child answered its last poll.
func (m *childManager) online(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.items[id]
	return state != nil && state.online
}

// isChildNode reports whether nodeID belongs to a configured child.
func (m *childManager) isChildNode(nodeID string) bool {
	_, _, ok := m.split(nodeID)
	return ok
}

// nodes returns the children's machines rewritten into this server's ID
// space. Machines whose controller chain already contains this server are
// dropped (two controllers listing each other).
func (m *childManager) nodes() []json.RawMessage {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []json.RawMessage
	for _, id := range m.order {
		state := m.items[id]
		if state == nil {
			continue
		}
		for _, node := range state.nodes {
			if rewritten, ok := m.rewriteNodeLocked(state, node); ok {
				out = append(out, rewritten)
			}
		}
	}
	return out
}

// nodeIDs returns the rewritten IDs of all currently known child machines.
func (m *childManager) nodeIDs() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, id := range m.order {
		state := m.items[id]
		if state == nil {
			continue
		}
		for _, node := range state.nodes {
			if fullID, _, ok := m.childNodeMetaLocked(state, node); ok {
				out = append(out, fullID)
			}
		}
	}
	return out
}

// onlineNodes returns the online machines of the reachable children, by child
// and named as that child names them. Children whose server ID is in skip are
// left out.
func (m *childManager) onlineNodes(skip map[string]bool) map[string][]string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]string{}
	for _, id := range m.order {
		state := m.items[id]
		if state == nil || !state.online || skip[state.serverID] {
			continue
		}
		for _, node := range state.nodes {
			var online bool
			if json.Unmarshal(node["online"], &online) != nil || !online {
				continue
			}
			if fullID, _, ok := m.childNodeMetaLocked(state, node); ok {
				out[id] = append(out[id], strings.TrimPrefix(fullID, id+childNodeSeparator))
			}
		}
	}
	return out
}

func (m *childManager) childNodeMetaLocked(state *childState, node map[string]json.RawMessage) (string, childNodeInfo, bool) {
	var childNodeID string
	if json.Unmarshal(node["id"], &childNodeID) != nil || childNodeID == "" || strings.ContainsAny(childNodeID, "/?#%\\ ") {
		return "", childNodeInfo{}, false
	}
	info := childNodeInfo{ID: state.cfg.ID, Name: state.cfg.Name, Path: []string{state.cfg.Name}, ServerOnline: state.online, OwnerVersion: state.version}
	if state.serverID != "" {
		info.Chain = []string{state.serverID}
	}
	var nested childNodeInfo
	if raw := node["child"]; len(raw) > 0 && json.Unmarshal(raw, &nested) == nil && nested.ID != "" {
		info.Path = append(info.Path, nested.Path...)
		info.Chain = append(info.Chain, nested.Chain...)
		info.Group = nested.Group
		info.OwnerVersion = nested.OwnerVersion
		info.ServerOnline = state.online && nested.ServerOnline
	} else {
		var groupID string
		_ = json.Unmarshal(node["group_id"], &groupID)
		if groupID != "" {
			info.Group = state.groups[groupID]
		}
	}
	self := m.id()
	for _, serverID := range info.Chain {
		if serverID != "" && serverID == self {
			return "", childNodeInfo{}, false
		}
	}
	if len(info.Path) > 8 {
		return "", childNodeInfo{}, false
	}
	return state.cfg.ID + childNodeSeparator + childNodeID, info, true
}

func (m *childManager) rewriteNodeLocked(state *childState, node map[string]json.RawMessage) (json.RawMessage, bool) {
	fullID, info, ok := m.childNodeMetaLocked(state, node)
	if !ok {
		return nil, false
	}
	copyNode := make(map[string]json.RawMessage, len(node)+1)
	for key, value := range node {
		copyNode[key] = value
	}
	copyNode["id"], _ = json.Marshal(fullID)
	copyNode["group_id"] = json.RawMessage(`""`)
	copyNode["child"], _ = json.Marshal(info)
	if !state.online {
		copyNode["online"] = json.RawMessage("false")
		delete(copyNode, "latency_ms")
	}
	data, err := json.Marshal(copyNode)
	if err != nil {
		return nil, false
	}
	return data, true
}

func (m *childManager) views() []childServerView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]childServerView, 0, len(m.order))
	for _, id := range m.order {
		state := m.items[id]
		if state == nil {
			continue
		}
		view := childServerView{ID: state.cfg.ID, Name: state.cfg.Name, URL: state.cfg.URL, Username: state.cfg.Username,
			HasCA: strings.TrimSpace(state.cfg.CAPEM) != "", KeyFingerprint: state.cfg.KeyFingerprint, Online: state.online,
			Error: state.err, KeyChanged: state.keyChanged, Version: state.version, ServerID: state.serverID, LatencyMs: state.latency}
		if !state.lastOK.IsZero() {
			last := state.lastOK
			view.LastOK = &last
		}
		if state.client != nil {
			view.AccountRole, view.AccountRoleName = state.client.account()
		}
		for _, node := range state.nodes {
			view.Nodes++
			var online bool
			if json.Unmarshal(node["online"], &online) == nil && online && state.online {
				view.OnlineNodes++
			}
		}
		out = append(out, view)
	}
	return out
}

// childServerInput is the add/update form.
type childServerInput struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	URL      string  `json:"url"`
	Username string  `json:"username"`
	Password *string `json:"password"`
	CAPEM    *string `json:"ca_pem"`

	retrust bool // forget the pinned key (not settable from JSON)
}

func newChildID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// probe logs in to a candidate child once, returning its key fingerprint and
// server identity, so a typo is reported before anything is saved.
func (m *childManager) probe(ctx context.Context, cfg childServerConfig) (string, string, error) {
	state, err := m.newState(cfg)
	if err != nil {
		return "", "", err
	}
	var fingerprint string
	state.client.onLearnKey = func(value string) { fingerprint = value }
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var nodes []json.RawMessage
	header, err := state.client.getJSON(ctx, "/api/nodes", maxChildNodesPayload, &nodes)
	if err != nil {
		return "", "", err
	}
	if fingerprint == "" {
		fingerprint = cfg.KeyFingerprint
	}
	serverID := ""
	if header != nil {
		serverID = header.Get("X-JarPilot-Server-ID")
	}
	if serverID != "" && serverID == m.id() {
		return "", "", fmt.Errorf("该地址就是本控制端，不能把自己添加为下级")
	}
	return fingerprint, serverID, nil
}

func (m *childManager) upsert(ctx context.Context, input childServerInput) (childServerView, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.URL = strings.TrimSpace(input.URL)
	input.Username = strings.TrimSpace(input.Username)
	if input.Name == "" || len([]rune(input.Name)) > 40 || strings.ContainsAny(input.Name, "\r\n\t") {
		return childServerView{}, fmt.Errorf("名称不能为空，且不超过 40 个字")
	}
	if input.Username == "" || len(input.Username) > 64 {
		return childServerView{}, fmt.Errorf("请填写下级控制端的账号")
	}
	base, err := parseChildURL(input.URL)
	if err != nil {
		return childServerView{}, err
	}
	input.URL = base.String()
	m.mu.Lock()
	var cfg childServerConfig
	if input.ID != "" {
		state := m.items[input.ID]
		if state == nil {
			m.mu.Unlock()
			return childServerView{}, fmt.Errorf("下级控制端不存在")
		}
		cfg = state.cfg
	} else if len(m.order) >= maxChildServers {
		m.mu.Unlock()
		return childServerView{}, fmt.Errorf("最多添加 %d 个下级控制端", maxChildServers)
	}
	for _, id := range m.order {
		if other := m.items[id]; other != nil && id != input.ID && strings.EqualFold(other.cfg.URL, input.URL) {
			m.mu.Unlock()
			return childServerView{}, fmt.Errorf("该地址已添加为下级控制端「%s」", other.cfg.Name)
		}
	}
	m.mu.Unlock()
	if input.retrust || cfg.URL != "" && !strings.EqualFold(cfg.URL, input.URL) {
		cfg.KeyFingerprint = "" // a different address is a different server
	}
	cfg.Name, cfg.URL, cfg.Username = input.Name, input.URL, input.Username
	if input.Password != nil {
		cfg.Password = *input.Password
	}
	if cfg.Password == "" {
		return childServerView{}, fmt.Errorf("请填写下级控制端账号的密码")
	}
	if input.CAPEM != nil {
		if len(*input.CAPEM) > 64<<10 {
			return childServerView{}, fmt.Errorf("CA 证书过大")
		}
		cfg.CAPEM = strings.TrimSpace(*input.CAPEM)
	}
	if base.Scheme != "https" {
		cfg.CAPEM = ""
	}
	fingerprint, _, err := m.probe(ctx, cfg)
	if err != nil {
		return childServerView{}, err
	}
	cfg.KeyFingerprint = fingerprint
	adding := cfg.ID == ""
	if adding {
		for {
			if cfg.ID, err = newChildID(); err != nil {
				return childServerView{}, err
			}
			m.mu.Lock()
			taken := m.items[cfg.ID] != nil
			m.mu.Unlock()
			if !taken {
				break
			}
		}
		cfg.Created = time.Now()
	}
	state, err := m.newState(cfg)
	if err != nil {
		return childServerView{}, err
	}
	m.mu.Lock()
	old := m.items[cfg.ID]
	if adding && old != nil {
		m.mu.Unlock()
		return childServerView{}, fmt.Errorf("下级控制端标识冲突，请重试")
	}
	if !adding && old == nil {
		m.mu.Unlock()
		return childServerView{}, fmt.Errorf("下级控制端已被删除")
	}
	if old != nil {
		if old.cancel != nil {
			old.cancel()
		}
		go m.relays.closeChild(cfg.ID) // relays hold the old address and trust
		state.nodes, state.groups, state.version, state.serverID = old.nodes, old.groups, old.version, old.serverID
	} else {
		m.order = append(m.order, cfg.ID)
	}
	m.items[cfg.ID] = state
	m.mu.Unlock()
	if err := m.save(); err != nil {
		return childServerView{}, fmt.Errorf("保存下级控制端失败: %w", err)
	}
	// Read the machine list once so the answer already shows it.
	m.refresh(ctx, state)
	m.mu.Lock()
	m.startLocked(state)
	m.mu.Unlock()
	for _, view := range m.views() {
		if view.ID == cfg.ID {
			return view, nil
		}
	}
	return childServerView{ID: cfg.ID, Name: cfg.Name, URL: cfg.URL}, nil
}

func (m *childManager) remove(id string) error {
	m.mu.Lock()
	state := m.items[id]
	if state == nil {
		m.mu.Unlock()
		return fmt.Errorf("下级控制端不存在")
	}
	if state.cancel != nil {
		state.cancel()
	}
	go m.relays.closeChild(id)
	delete(m.items, id)
	for i, item := range m.order {
		if item == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	m.mu.Unlock()
	return m.save()
}

// retrust forgets the pinned key so the next contact learns the current one.
func (m *childManager) retrust(ctx context.Context, id string) (childServerView, error) {
	m.mu.Lock()
	state := m.items[id]
	if state == nil {
		m.mu.Unlock()
		return childServerView{}, fmt.Errorf("下级控制端不存在")
	}
	cfg := state.cfg
	m.mu.Unlock()
	password := cfg.Password
	ca := cfg.CAPEM
	return m.upsert(ctx, childServerInput{ID: cfg.ID, Name: cfg.Name, URL: cfg.URL, Username: cfg.Username, Password: &password, CAPEM: &ca, retrust: true})
}

// reconnect drops the cached session and polls at once.
func (m *childManager) reconnect(id string) error {
	m.mu.Lock()
	state := m.items[id]
	m.mu.Unlock()
	if state == nil {
		return fmt.Errorf("下级控制端不存在")
	}
	if state.client != nil {
		state.client.mu.Lock()
		state.client.session, state.client.csrf = "", ""
		state.client.serverKey = nil
		state.client.loginAfter, state.client.loginFails = time.Time{}, 0
		state.client.mu.Unlock()
	}
	select {
	case state.wake <- struct{}{}:
	default:
	}
	return nil
}

// wakeAll asks every poller to refresh now, after a forwarded change.
func (m *childManager) wake(id string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	state := m.items[id]
	m.mu.Unlock()
	if state == nil {
		return
	}
	select {
	case state.wake <- struct{}{}:
	default:
	}
}

// nodeLabel returns a display name for a child machine.
func (m *childManager) nodeLabel(nodeID string) string {
	state, childNodeID, ok := m.split(nodeID)
	if !ok {
		return nodeID
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, node := range state.nodes {
		var id, name, label string
		_ = json.Unmarshal(node["id"], &id)
		if id != childNodeID {
			continue
		}
		_ = json.Unmarshal(node["name"], &name)
		_ = json.Unmarshal(node["label"], &label)
		if label != "" {
			name = label
		}
		return state.cfg.Name + " / " + name
	}
	return state.cfg.Name + " / " + childNodeID
}

// childServerHeaders identify this controller on /api/nodes so a parent can
// show its version and refuse loops.
func (m *childManager) childServerHeaders(w http.ResponseWriter) {
	if m == nil {
		return
	}
	if id := m.id(); id != "" {
		w.Header().Set("X-JarPilot-Server-ID", id)
	}
	w.Header().Set("X-JarPilot-Server-Version", version.Version)
}

func jsonArray(items []json.RawMessage) []byte {
	var buffer bytes.Buffer
	buffer.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			buffer.WriteByte(',')
		}
		buffer.Write(item)
	}
	buffer.WriteString("]\n")
	return buffer.Bytes()
}
