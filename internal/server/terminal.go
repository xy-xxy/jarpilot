package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

// terminalOwners remembers who started a terminal command: its output may hold
// anything, so nobody else can read or stop it, not even another manager.
type terminalOwners struct {
	mu    sync.Mutex
	items map[string]terminalOwner
}

type terminalOwner struct {
	node, user string
	expires    time.Time
}

// A finished command can still be read for a while.
const terminalOwnerGrace = 15 * time.Minute

func (t *terminalOwners) add(id, node, user string, timeout time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for key, owner := range t.items {
		if now.After(owner.expires) {
			delete(t.items, key)
		}
	}
	if t.items == nil {
		t.items = map[string]terminalOwner{}
	}
	t.items[id] = terminalOwner{node: node, user: user, expires: now.Add(timeout + terminalOwnerGrace)}
}

func (t *terminalOwners) owns(id, node, user string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	owner, ok := t.items[id]
	return ok && owner.node == node && owner.user == user && time.Now().Before(owner.expires)
}

// mayRunTerminal decides by the right to run commands also where the request
// only reads: a role may hold that right without being a manager otherwise, and
// a manager role may have lost it.
func (a *apiServer) mayRunTerminal(r *http.Request) bool {
	if a.accounts == nil {
		return canManage(a.roleOf(r))
	}
	p := a.principalOf(r)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	const path = "/api/nodes/n/terminal"
	return canManage(a.accounts.effectiveRole(roleID, p.Role, http.MethodPost, path)) && a.accounts.actionAllowed(roleID, http.MethodPost, path)
}

// terminalAllowed answers the request itself if it may not go on.
func (a *apiServer) terminalAllowed(w http.ResponseWriter, r *http.Request, nodeID string, supported func(proto.NodeInfo) bool) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !a.mayRunTerminal(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可执行终端命令"))
		return false
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	ok := entry != nil && entry.conn != nil && supported(entry.info)
	a.hub.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 离线或版本过旧，请先升级并连接"))
	}
	return ok
}

func decodeTerminalCommand(w http.ResponseWriter, r *http.Request, p *proto.TerminalExecPayload) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(p); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("命令参数无效: %w", err))
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("命令请求只能包含一个 JSON 对象"))
		return false
	}
	return true
}

func writeTerminalReply(w http.ResponseWriter, data json.RawMessage, err error) {
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func terminalStreams(info proto.NodeInfo) bool { return info.TerminalStream }

// handleTerminalStart starts a command whose output is read while it runs.
func (a *apiServer) handleTerminalStart(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.terminalAllowed(w, r, nodeID, terminalStreams) {
		return
	}
	var p proto.TerminalExecPayload
	if !decodeTerminalCommand(w, r, &p) {
		return
	}
	p, err := proto.NormalizeTerminalStart(p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionTerminalStart, "", p, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var result proto.TerminalStartResult
	if json.Unmarshal(data, &result) != nil || result.ID == "" {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 返回了无效的终端结果"))
		return
	}
	a.terminals.add(result.ID, nodeID, a.principalOf(r).Username, time.Duration(p.TimeoutSeconds)*time.Second)
	writeJSON(w, http.StatusOK, result)
}

func (a *apiServer) terminalOwned(w http.ResponseWriter, r *http.Request, nodeID, id string) bool {
	if !a.terminalAllowed(w, r, nodeID, terminalStreams) {
		return false
	}
	if !a.terminals.owns(id, nodeID, a.principalOf(r).Username) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("终端命令不存在，或不是由当前账号执行"))
		return false
	}
	return true
}

// handleTerminalRead waits a little for output, so that it arrives as it is
// written without asking all the time.
func (a *apiServer) handleTerminalRead(w http.ResponseWriter, r *http.Request, nodeID, id string) {
	if !a.terminalOwned(w, r, nodeID, id) {
		return
	}
	query := r.URL.Query()
	offset, err := strconv.ParseInt(query.Get("offset"), 10, 64)
	wait, waitErr := strconv.Atoi(query.Get("wait"))
	if err != nil || offset < 0 || waitErr != nil || wait < 0 || wait > 20 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("输出位置或等待时间无效"))
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionTerminalRead, "", proto.TerminalReadPayload{ID: id, Offset: offset, WaitMS: wait * 1000}, time.Duration(wait+20)*time.Second)
	writeTerminalReply(w, data, err)
}

func (a *apiServer) handleTerminalStop(w http.ResponseWriter, r *http.Request, nodeID, id string) {
	if !a.terminalOwned(w, r, nodeID, id) {
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionTerminalStop, "", proto.TerminalStopPayload{ID: id}, 20*time.Second)
	writeTerminalReply(w, data, err)
}

// handleTerminalExec runs a command and answers once it has ended, for Agents
// that cannot stream and for scripts.
func (a *apiServer) handleTerminalExec(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	if !a.terminalAllowed(w, r, nodeID, func(info proto.NodeInfo) bool { return info.TerminalExec }) {
		return
	}
	var p proto.TerminalExecPayload
	if !decodeTerminalCommand(w, r, &p) {
		return
	}
	p, err := proto.NormalizeTerminalExec(p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionTerminalExec, "", p, time.Duration(p.TimeoutSeconds+15)*time.Second)
	writeTerminalReply(w, data, err)
}
