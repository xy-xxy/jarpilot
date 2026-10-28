package server

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"jarpilot/internal/agent"
)

const auditMaxSize = 10 << 20

// Auditor 操作审计：所有变更请求记 JSONL 到 audit.log（10MB 轮转）
type Auditor struct {
	mu   sync.Mutex
	path string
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
}

func NewAuditor(path string) *Auditor { return &Auditor{path: path} }

// Clear and Log share a mutex so rotation cannot replace either file mid-clear.
func (a *Auditor) Clear() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	base, file := filepath.Dir(a.path), filepath.Base(a.path)
	for _, name := range []string{file, file + ".1"} {
		if _, err := agent.ResolveLogFile(base, name); err != nil {
			return err
		}
	}
	for _, name := range []string{file, file + ".1"} {
		if err := agent.TruncateLogFile(base, name); err != nil {
			return err
		}
	}
	return nil
}

func (a *Auditor) Log(role string, r *http.Request, status int) {
	a.LogUser(role, "", r, status)
}

func (a *Auditor) LogUser(role, username string, r *http.Request, status int) {
	a.LogUserDuration(role, username, r, status, 0)
}

func (a *Auditor) LogUserDuration(role, username string, r *http.Request, status int, durationMs int64) {
	ip := r.RemoteAddr
	if h, _, err := net.SplitHostPort(ip); err == nil {
		ip = h
	}
	e := AuditEntry{
		Time:       time.Now().Format("2006-01-02 15:04:05"),
		Role:       role,
		Username:   username,
		IP:         ip,
		Method:     r.Method,
		Path:       r.URL.Path,
		Status:     status,
		DurationMs: durationMs,
	}
	data, err := json.Marshal(e)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if fi, err := os.Stat(a.path); err == nil && fi.Size() > auditMaxSize {
		_ = os.Remove(a.path + ".1")
		_ = os.Rename(a.path, a.path+".1")
	}
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Close()
}

// ReadLast 返回最近 n 条（新的在前）
func (a *Auditor) ReadLast(n int) []AuditEntry {
	if n <= 0 || n > 1000 {
		n = 200
	}
	lines, err := agent.ReadLastLines(a.path, n)
	if err != nil {
		return []AuditEntry{}
	}
	out := make([]AuditEntry, 0, len(lines))
	for i := len(lines) - 1; i >= 0; i-- {
		var e AuditEntry
		if json.Unmarshal([]byte(lines[i]), &e) == nil && e.Time != "" {
			out = append(out, e)
		}
	}
	return out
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
