package server

import (
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

// Auditor 操作审计：所有变更请求记 JSONL，每天一个文件
// （数据目录 audit/audit-2006-01-02.log），保留 30 天。
type Auditor struct {
	mu sync.Mutex
	// archiveMu is held for reading while a recorded file is open to be read,
	// one day at a time, and for writing while files are removed or replaced:
	// Windows does neither to an open file. Appending does not take it. It is
	// taken after mu, and mu never while it is held.
	archiveMu sync.RWMutex
	// path is the audit.log of earlier versions, moved into the daily files
	// on first use; dir holds the daily files.
	path, dir string
	now       func() time.Time
	moved     bool   // the earlier audit.log has been moved
	pruned    string // the day old files were last removed on
}

type AuditEntry struct {
	Time       string `json:"time"`
	Role       string `json:"role"`
	Username   string `json:"username,omitempty"`
	IP         string `json:"ip"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Status     int    `json:"status"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	// Via names the MCP token a request came with. Tool names the MCP tool
	// of a call that only read: such calls are recorded once each, while a
	// call that changes something is recorded by its requests.
	Via  string `json:"via,omitempty"`
	Tool string `json:"tool,omitempty"`
	// Command is a terminal command, or the SQL or Redis command of a
	// database query, in full. Query and Request are what the request
	// carried, secrets hidden. Only the super administrator reads these,
	// and Result.
	Command string `json:"command,omitempty"`
	// Result sums up how a database command went: rows returned or
	// affected, or the error; never the data.
	Result string `json:"result,omitempty"`
	// CommandID links a streamed command's start to its "END" entry.
	CommandID string          `json:"command_id,omitempty"`
	Query     string          `json:"query,omitempty"`
	Request   json.RawMessage `json:"request,omitempty"`
	// Exit is how a terminal command ended, on the "END" entry written when
	// it ends.
	Exit *auditExit `json:"exit,omitempty"`
	// EndTime is when a streamed command ended. It is never recorded: a
	// search adds it, with Exit, to the start of the command.
	EndTime string `json:"end_time,omitempty"`
}

type auditExit struct {
	Code     int  `json:"code"`
	TimedOut bool `json:"timed_out,omitempty"`
	Stopped  bool `json:"stopped,omitempty"`
	// Unknown says why the end could not be learnt: the Agent restarted, or
	// the machine stayed unreachable.
	Unknown string `json:"unknown,omitempty"`
}

// withoutDetail drops what only the super administrator may read.
func (e AuditEntry) withoutDetail() AuditEntry {
	e.Command, e.Query, e.Request, e.Result = "", "", nil, ""
	return e
}

func NewAuditor(path string) *Auditor {
	return &Auditor{path: path, dir: filepath.Join(filepath.Dir(path), "audit"), now: time.Now}
}

func (a *Auditor) Log(role string, r *http.Request, status int) {
	a.LogUser(role, "", r, status)
}

func (a *Auditor) LogUser(role, username string, r *http.Request, status int) {
	a.LogUserDuration(role, username, r, status, 0)
}

func (a *Auditor) LogUserDuration(role, username string, r *http.Request, status int, durationMs int64) {
	a.LogDetail(role, username, r, status, durationMs, auditDetail{})
}

// LogDetail records a request with what it carried.
func (a *Auditor) LogDetail(role, username string, r *http.Request, status int, durationMs int64, d auditDetail) {
	e := AuditEntry{
		Time:       time.Now().Format("2006-01-02 15:04:05"),
		Role:       role,
		Username:   username,
		IP:         auditIP(r),
		Method:     r.Method,
		Path:       r.URL.Path,
		Status:     status,
		DurationMs: durationMs,
		Command:    d.Command,
		CommandID:  d.CommandID,
		Query:      d.Query,
		Request:    d.Request,
		Exit:       d.Exit,
		Result:     d.Result,
	}
	if p, ok := r.Context().Value(principalContextKey{}).(principal); ok && p.MCPName != "" {
		e.Via = mcpVia(p)
	}
	a.write(e)
}

// auditIP is the address recorded for a request: the peer's.
func auditIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

func mcpVia(p principal) string { return "MCP · " + p.MCPName }

// LogMCPRead records an MCP tool call that only read, under the path it read.
func (a *Auditor) LogMCPRead(p principal, ip, path, tool string, status int, durationMs int64) {
	a.write(AuditEntry{Time: time.Now().Format("2006-01-02 15:04:05"), Role: p.Role, Username: p.Username, IP: ip,
		Method: "MCP", Path: path, Status: status, DurationMs: durationMs, Via: mcpVia(p), Tool: tool})
}

// statusRecorder 捕获响应码用于审计
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}
