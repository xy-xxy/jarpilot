package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func logClearHandler(t *testing.T) (http.Handler, Paths, *Hub) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "tok", UIPassword: "admin", ViewerPassword: "viewer"}
	hub := NewHub("tok", paths.NodesFile())
	return NewHandler(hub, cfg, paths, nil), paths, hub
}

func logClearRequest(h http.Handler, method, path, pass, body, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://console.example"+path, strings.NewReader(body))
	r.SetBasicAuth("u", pass)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestServerLogReadAndClearPreservesAppendFD(t *testing.T) {
	h, paths, _ := logClearHandler(t)
	f, err := os.OpenFile(paths.ServerLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("before\n"); err != nil {
		t.Fatal(err)
	}
	w := logClearRequest(h, "GET", "/api/server/logs", "viewer", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "before") {
		t.Fatalf("viewer read: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		pass, origin string
		want         int
	}{{"viewer", "", 403}, {"admin", "https://evil.example", 403}, {"admin", "", 200}} {
		w := logClearRequest(h, "POST", "/api/server/logs/clear", tc.pass, `{}`, tc.origin)
		if w.Code != tc.want {
			t.Fatalf("clear status=%d want=%d: %s", w.Code, tc.want, w.Body)
		}
	}
	if _, err := f.WriteString("after\n"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(paths.ServerLog()); err != nil || string(data) != "after\n" {
		t.Fatalf("append after clear: %q %v", data, err)
	}
	for _, file := range []string{"server.log", "server-upgrade.log"} {
		path := filepath.Join(paths.LogsDir(), file+".1")
		if err := os.WriteFile(path, []byte("previous\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		w := logClearRequest(h, "GET", "/api/server/logs?file="+file+"&prev=1", "viewer", "", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "previous") {
			t.Fatalf("previous read: %d %s", w.Code, w.Body)
		}
		w = logClearRequest(h, "POST", "/api/server/logs/clear", "admin", `{"file":"`+file+`","prev":true}`, "")
		if w.Code != 200 {
			t.Fatalf("previous clear: %d %s", w.Code, w.Body)
		}
		if data, _ := os.ReadFile(path); len(data) != 0 {
			t.Fatal("previous system log not cleared")
		}
	}
	for _, body := range []string{`{"file":"server.yaml"}`, `{"file":"../secret.log"}`, `{"file":"server.log.1"}`, `{"prev":`, `{} {}`, `{"path":"server.log"}`} {
		if w := logClearRequest(h, "POST", "/api/server/logs/clear", "admin", body, ""); w.Code != 400 {
			t.Fatalf("invalid body %q HTTP %d", body, w.Code)
		}
	}
	if w := logClearRequest(h, "GET", "/api/server/logs?file=../secret.log", "viewer", "", ""); w.Code != 400 {
		t.Fatal("unrestricted server log read")
	}
	if w := logClearRequest(h, "GET", "/api/server/logs/clear", "admin", "", ""); w.Code != 405 {
		t.Fatal("GET cleared runtime log")
	}
}

func TestAuditClearKeepsItsOwnAuditEntry(t *testing.T) {
	h, paths, _ := logClearHandler(t)
	audit := NewAuditor(paths.AuditLog())
	audit.Log("admin", httptest.NewRequest("POST", "/api/before", nil), 200)
	// An earlier day's file and the audit.log of an earlier version go too.
	yesterday := time.Now().AddDate(0, 0, -1).Format(auditDayLayout)
	if err := os.WriteFile(filepath.Join(paths.Base, "audit", auditFileName(yesterday)), []byte(`{"time":"`+yesterday+` 10:00:00","path":"/api/old"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.AuditLog()+".1", []byte("previous audit"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(paths.Base, "audit", "audit-2026-01.zip")
	if err := os.WriteFile(archive, []byte("zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := logClearRequest(h, "POST", "/api/audit/clear", "viewer", `{}`, ""); w.Code != 403 {
		t.Fatal("viewer cleared audit")
	}
	w := logClearRequest(h, "POST", "/api/audit/clear", "admin", `{}`, "")
	if w.Code != 200 {
		t.Fatalf("audit clear: %d %s", w.Code, w.Body)
	}
	entries := audit.ReadLast(10)
	if len(entries) != 1 || entries[0].Path != "/api/audit/clear" || entries[0].Status != 200 {
		t.Fatalf("clear was not audited: %+v", entries)
	}
	if _, err := os.Stat(paths.AuditLog() + ".1"); !os.IsNotExist(err) {
		t.Fatalf("earlier audit kept: %v", err)
	}
	if files := audit.dayFiles(); len(files) != 1 || files[0] != auditFileName(time.Now().Format(auditDayLayout)) {
		t.Fatalf("files after clear: %v", files)
	}
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatalf("monthly zip kept after clear: %v", err)
	}
}

func TestAuditClearRejectsSymlinkWithoutClearingOtherFile(t *testing.T) {
	h, paths, _ := logClearHandler(t)
	secret := filepath.Join(t.TempDir(), "secret.log")
	if err := os.WriteFile(secret, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(paths.Base, "audit")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format(auditDayLayout)
	keep := filepath.Join(dir, auditFileName(today))
	if err := os.WriteFile(keep, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, auditFileName(time.Now().AddDate(0, 0, -1).Format(auditDayLayout)))); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	if err := NewAuditor(paths.AuditLog()).Clear(); err == nil {
		t.Fatal("accepted a daily audit symlink")
	}
	if data, _ := os.ReadFile(keep); string(data) != "keep\n" {
		t.Fatal("preflight failure partially cleared current audit")
	}
	if w := logClearRequest(h, "POST", "/api/audit/clear", "admin", `{}`, ""); w.Code != 400 {
		t.Fatal("API ignored clear error")
	}
	if data, _ := os.ReadFile(secret); string(data) != "outside" {
		t.Fatal("audit clear changed symlink target")
	}
	// The audit.log of an earlier version as a symlink is refused as well.
	if err := os.Remove(filepath.Join(dir, auditFileName(time.Now().AddDate(0, 0, -1).Format(auditDayLayout)))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, paths.AuditLog()+".1"); err != nil {
		t.Fatal(err)
	}
	if err := NewAuditor(paths.AuditLog()).Clear(); err == nil {
		t.Fatal("accepted an earlier audit symlink")
	}
	// The refused clear request above was recorded after "keep".
	if data, _ := os.ReadFile(keep); !strings.HasPrefix(string(data), "keep\n") {
		t.Fatal("earlier symlink: current audit cleared")
	}
	if err := os.Symlink(secret, paths.ServerLog()); err != nil {
		t.Fatal(err)
	}
	if w := logClearRequest(h, "POST", "/api/server/logs/clear", "admin", `{}`, ""); w.Code != 400 {
		t.Fatal("runtime clear accepted symlink")
	}
}

func TestServerLogClearRejectsHardLinkedConfig(t *testing.T) {
	h, paths, _ := logClearHandler(t)
	if err := os.WriteFile(paths.Config(), []byte("configuration"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(paths.Config(), paths.ServerLog()); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if w := logClearRequest(h, "POST", "/api/server/logs/clear", "admin", `{}`, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("hard-linked log clear returned %d", w.Code)
	}
	if data, _ := os.ReadFile(paths.Config()); string(data) != "configuration" {
		t.Fatal("clearing runtime log changed config")
	}
}

func TestRemoteLogClearAuthorizationAndForwarding(t *testing.T) {
	h, _, hub := logClearHandler(t)
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var messages []proto.Message
	fail := false
	conn.writeFn = func(m *proto.Message) error {
		messages = append(messages, *m)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: !fail, Data: json.RawMessage(`{"result":"ok"}`), Error: "invalid log path"}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{conn: conn}
	for _, tc := range []struct{ path, action, name string }{
		{"/api/nodes/n/services/app/logs/clear", proto.ActionClearLogs, "app"},
		{"/api/nodes/n/agentlog/clear", proto.ActionAgentLogClear, ""},
		{"/api/nodes/n/nginx/logs/clear", proto.ActionNginxLogClear, ""},
	} {
		for _, auth := range []struct {
			pass, origin string
			want         int
		}{{"viewer", "", 403}, {"admin", "https://evil.example", 403}, {"admin", "", 200}} {
			before := len(messages)
			w := logClearRequest(h, "POST", tc.path, auth.pass, `{"file":"access.log","prev":true}`, auth.origin)
			if w.Code != auth.want {
				t.Fatalf("%s status=%d want=%d: %s", tc.path, w.Code, auth.want, w.Body)
			}
			if auth.want != 200 {
				if len(messages) != before {
					t.Fatal("unauthorized clear reached agent")
				}
				continue
			}
			m := messages[len(messages)-1]
			var payload proto.LogsPayload
			if err := json.Unmarshal(m.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if m.Action != tc.action || m.Name != tc.name || payload.File != "access.log" || !payload.Prev {
				t.Fatalf("incorrect clear RPC: %+v %s", m, m.Payload)
			}
		}
		before := len(messages)
		if w := logClearRequest(h, "POST", tc.path, "admin", `{"file":`, ""); w.Code != 400 || len(messages) != before {
			t.Fatal("malformed clear reached agent")
		}
		if w := logClearRequest(h, "GET", tc.path, "admin", "", ""); w.Code != 405 || len(messages) != before {
			t.Fatal("GET dispatched clear")
		}
	}
	w := logClearRequest(h, "GET", "/api/nodes/n/agentlog?file=agent-upgrade.log&prev=1", "viewer", "", "")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var payload proto.LogsPayload
	m := messages[len(messages)-1]
	_ = json.Unmarshal(m.Payload, &payload)
	if m.Action != proto.ActionAgentLog || payload.File != "agent-upgrade.log" || !payload.Prev {
		t.Fatal("agent system log selector not forwarded")
	}
	fail = true
	if w := logClearRequest(h, "POST", "/api/nodes/n/services/app/logs/clear", "admin", `{}`, ""); w.Code != 502 {
		t.Fatal("agent clear error was ignored")
	}
}

func TestAuditClearAndLogShareSynchronization(t *testing.T) {
	audit := NewAuditor(filepath.Join(t.TempDir(), "audit.log"))
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				audit.Log("admin", httptest.NewRequest("POST", "/api/test", nil), 200)
				if err := audit.Clear(); err != nil {
					t.Errorf("clear: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	audit.Log("admin", httptest.NewRequest("POST", "/api/final", nil), 200)
	entries := audit.ReadLast(100)
	if len(entries) != 1 || entries[0].Path != "/api/final" {
		t.Fatalf("unexpected final audit: %+v", entries)
	}
}
