package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// Terminal commands are recorded in full when they start, and again with how
// they ended; only the super administrator reads them.
func TestAuditRecordsCommandsAndTheirEnd(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct{ name, role string }{{"manager1", "manager"}, {"viewer1", "viewer"}} {
		if err := accounts.create(u.name, u.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(u.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	const id = "0123456789abcdef0123456789abcdef"
	hub := NewHub(cfg.Token, paths.NodesFile())
	var mu sync.Mutex
	endReads := 0
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(msg *proto.Message) error {
		data, failure := `{}`, ""
		switch msg.Action {
		case proto.ActionTerminalStart:
			data = `{"id":"` + id + `"}`
		case proto.ActionTerminalRead:
			var p proto.TerminalReadPayload
			_ = json.Unmarshal(msg.Payload, &p)
			if p.Offset != terminalEndOffset || p.WaitMS != 20000 {
				t.Errorf("end watcher read %+v", p)
			}
			mu.Lock()
			endReads++
			done := endReads > 1 // the first wait passes without an end
			mu.Unlock()
			data = `{"output":"","offset":40,"exit_code":0,"duration_ms":1}`
			if done {
				data = `{"output":"","offset":40,"done":true,"exit_code":2,"duration_ms":1500}`
			}
		case proto.ActionTerminalExec:
			data = `{"output":"up 3 days","exit_code":0,"duration_ms":12}`
		case proto.ActionDBQuery:
			var q proto.DBQueryPayload
			_ = json.Unmarshal(msg.Payload, &q)
			switch {
			case strings.Contains(q.Query, "boom"):
				failure = "Table 'app.boom' doesn't exist"
			case strings.HasPrefix(q.Query, "SELECT"):
				data = `{"columns":["id"],"rows":[["row-data-1"],["row-data-2"]],"truncated":false}`
			default:
				data = `{"affected":3,"text":"执行成功，影响 3 行"}`
			}
		case proto.ActionDBBatch:
			data = `{"results":[{"affected":3,"text":"ok"},{"columns":["id"],"rows":[["row-data-7"]]}]}`
		}
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[msg.ID]
			delete(conn.pending, msg.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{OK: failure == "", Error: failure, Data: json.RawMessage(data)}
			}
		}()
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", Name: "app-01", TerminalExec: true, TerminalStream: true}, conn: conn}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	request := func(user, password, method, path, body string) *httptest.ResponseRecorder {
		var data []byte
		if body != "" {
			data = []byte(body)
		}
		return basicRequest(t, h, method, path, user, password, data)
	}
	audit := func(user, password string) []AuditEntry {
		w := request(user, password, http.MethodGet, "/api/audit?n=50", "")
		var out struct {
			Entries []AuditEntry `json:"entries"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("audit as %s: %d %s", user, w.Code, w.Body.String())
		}
		return out.Entries
	}
	const secretCommand = `mysql -uroot -pS3cret -e "select 1"; echo 完成`
	if w := request("admin", "initial-admin-password", http.MethodPost, "/api/nodes/n/terminal/start", `{"command":`+jsonText(secretCommand)+`,"timeout_seconds":60}`); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	if w := request("manager1", "test-password-123", http.MethodPost, "/api/nodes/n/terminal", `{"command":"uptime"}`); w.Code != http.StatusOK {
		t.Fatalf("exec: %d %s", w.Code, w.Body.String())
	}
	// A refused attempt is recorded with the command it tried.
	if w := request("viewer1", "test-password-123", http.MethodPost, "/api/nodes/n/terminal/start", `{"command":"rm -rf /tmp/x"}`); w.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", w.Code)
	}

	find := func(entries []AuditEntry, method, path, command string) *AuditEntry {
		for i := range entries {
			if entries[i].Method == method && entries[i].Path == path && entries[i].Command == command {
				return &entries[i]
			}
		}
		return nil
	}
	var entries []AuditEntry
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		entries = audit("admin", "initial-admin-password")
		if find(entries, "END", "/api/nodes/n/terminal/"+id, secretCommand) != nil {
			break
		}
	}
	// The start and the end of a streamed command carry its id, so that the
	// page shows them as one.
	start := find(entries, http.MethodPost, "/api/nodes/n/terminal/start", secretCommand)
	if start == nil || start.Status != http.StatusOK || string(start.Request) != `{"timeout_seconds":60}` || start.CommandID != id || start.Exit != nil {
		t.Fatalf("start entry: %+v", start)
	}
	end := find(entries, "END", "/api/nodes/n/terminal/"+id, secretCommand)
	if end == nil || end.Exit == nil || end.Exit.Code != 2 || end.DurationMs != 1500 || end.Username != "admin" || end.CommandID != id {
		t.Fatalf("end entry: %+v in %+v", end, entries)
	}
	// A command run to the end in one request is one entry, with how it ended.
	exec := find(entries, http.MethodPost, "/api/nodes/n/terminal", "uptime")
	if exec == nil || exec.Exit == nil || exec.Exit.Code != 0 || exec.Username != "manager1" || exec.CommandID != "" {
		t.Fatalf("exec entry: %+v", exec)
	}
	for _, e := range entries {
		if e.Method == "END" && e.Command == "uptime" {
			t.Fatalf("separate end entry for a command run in one request: %+v", e)
		}
	}
	if refused := find(entries, http.MethodPost, "/api/nodes/n/terminal/start", "rm -rf /tmp/x"); refused == nil || refused.Status != http.StatusForbidden {
		t.Fatalf("refused attempt: %+v", refused)
	}
	for _, e := range entries {
		if strings.Contains(string(e.Request), "up 3 days") || strings.Contains(e.Command, "up 3 days") {
			t.Fatalf("output recorded: %+v", e)
		}
	}

	// SQL is kept in full on one entry, with how it went but not the data.
	longSQL := "SELECT id FROM orders WHERE note = '" + strings.Repeat("长", 2000) + "'"
	for _, body := range []string{`{"query":` + jsonText(longSQL) + `,"expected":"r1"}`, `{"query":"UPDATE t SET a=1"}`,
		`{"query":"UPDATE t SET a=1; SELECT id FROM t","batch":true}`, `{"query":"SELECT * FROM boom"}`} {
		request("admin", "initial-admin-password", http.MethodPost, "/api/nodes/n/db/conn1/query", body)
	}
	entries = audit("admin", "initial-admin-password")
	const queryPath = "/api/nodes/n/db/conn1/query"
	if e := find(entries, http.MethodPost, queryPath, longSQL); e == nil || e.Status != http.StatusOK || e.Result != "返回 2 行" || string(e.Request) != `{"expected":"r1"}` {
		t.Fatalf("long SELECT entry: %+v", e)
	}
	if e := find(entries, http.MethodPost, queryPath, "UPDATE t SET a=1"); e == nil || e.Result != "影响 3 行" {
		t.Fatalf("UPDATE entry: %+v", e)
	}
	if e := find(entries, http.MethodPost, queryPath, "UPDATE t SET a=1; SELECT id FROM t"); e == nil || e.Result != "批量 2 条：影响 3 行，返回 1 行" || string(e.Request) != `{"batch":true}` {
		t.Fatalf("batch entry: %+v", e)
	}
	if e := find(entries, http.MethodPost, queryPath, "SELECT * FROM boom"); e == nil || e.Status != http.StatusBadGateway || !strings.HasPrefix(e.Result, "失败：") || !strings.Contains(e.Result, "app.boom") {
		t.Fatalf("failed query entry: %+v", e)
	}
	if raw, _ := json.Marshal(entries); strings.Contains(string(raw), "row-data") {
		t.Fatalf("query data recorded: %s", raw)
	}

	// A manager sees the entries, without commands or bodies.
	managed := audit("manager1", "test-password-123")
	if len(managed) != len(entries) {
		t.Fatalf("manager sees %d of %d entries", len(managed), len(entries))
	}
	raw, _ := json.Marshal(managed)
	if strings.Contains(string(raw), "S3cret") || strings.Contains(string(raw), "uptime") || strings.Contains(string(raw), `"request"`) || strings.Contains(string(raw), "返回 2 行") || strings.Contains(string(raw), "orders") {
		t.Fatalf("manager reads details: %s", raw)
	}
	if e := find(managed, "END", "/api/nodes/n/terminal/"+id, ""); e == nil || e.CommandID != id {
		t.Fatalf("manager lacks the end entry or its link: %s", raw)
	}
	w := request("manager1", "test-password-123", http.MethodGet, "/api/operations", "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "S3cret") || !strings.Contains(w.Body.String(), `"END"`) {
		t.Fatalf("recent operations for a manager: %d %s", w.Code, w.Body.String())
	}
	if w := request("admin", "initial-admin-password", http.MethodGet, "/api/operations", ""); !strings.Contains(w.Body.String(), "S3cret") {
		t.Fatalf("recent operations for the super administrator lack the command: %s", w.Body.String())
	}
}

func jsonText(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// What a request carried is kept with secrets hidden, file contents measured
// and long lists cut, and the handler still reads the body unchanged.
func TestAuditDetailHidesSecrets(t *testing.T) {
	list := make([]int, 150)
	payload := map[string]any{
		"name": "db1", "password": "p@ss", "password_set": true, "keep_password": false,
		"db":      map[string]any{"user": "u", "password": "x", "host": "10.0.0.9"},
		"content": "server:\n  port: 8080\n",
		"values":  map[string]any{"API_TOKEN": "t0ken", "PORT": "80"},
		"source":  map[string]any{"type": "pull", "username": "me", "password": "registry-pass"},
		"list":    list,
		"query":   strings.Repeat("x", auditTextLimit+10),
	}
	body, _ := json.Marshal(payload)
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/db?expected=3&token=zz", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	d := captureAuditDetail(r)
	if rest, _ := io.ReadAll(r.Body); string(rest) != string(body) {
		t.Fatalf("handler body changed: %s", rest)
	}
	var kept map[string]any
	if err := json.Unmarshal(d.Request, &kept); err != nil {
		t.Fatalf("request %s: %v", d.Request, err)
	}
	text := string(d.Request)
	for _, secret := range []string{"p@ss", `"x"`, "t0ken", "registry-pass", "port: 8080"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s kept: %s", secret, text)
		}
	}
	db := kept["db"].(map[string]any)
	values := kept["values"].(map[string]any)
	if kept["password"] != "（已隐藏）" || kept["password_set"] != true || kept["keep_password"] != false || db["password"] != "（已隐藏）" || db["host"] != "10.0.0.9" ||
		values["API_TOKEN"] != "（已隐藏）" || values["PORT"] != "80" || kept["content"] != "（21 字节，内容未记录）" || kept["name"] != "db1" {
		t.Errorf("kept: %s", text)
	}
	if items := kept["list"].([]any); len(items) != auditArrayLimit+1 || items[auditArrayLimit] != "…（共 150 项）" {
		t.Errorf("list: %d items", len(items))
	}
	if q := kept["query"].(string); !strings.HasSuffix(q, "…（共 4106 字节）") {
		t.Errorf("long text not cut: %q", q[len(q)-30:])
	}
	if d.Query != "expected=3&token=（已隐藏）" || d.Command != "" {
		t.Errorf("query %q command %q", d.Query, d.Command)
	}

	// Uploads keep only their query; oversized bodies are noted.
	upload := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar?restart=1", strings.NewReader("--x\r\n"))
	upload.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	if d := captureAuditDetail(upload); d.Request != nil || d.Query != "restart=1" {
		t.Errorf("upload detail: %+v", d)
	}
	big := httptest.NewRequest(http.MethodPost, "/api/nodes/n/db", strings.NewReader("{}"))
	big.ContentLength = maxRequestBodySize + 1
	if d := captureAuditDetail(big); !strings.Contains(string(d.Request), "过大未记录") {
		t.Errorf("big body: %s", d.Request)
	}
}

// Resetting the RustFS password saves the service with the new password in
// RUSTFS_SECRET_KEY: the operation record keeps the rest, not the password.
func TestAuditHidesRustFSPassword(t *testing.T) {
	body := `{"name":"store","kind":"rustfs","exec":["/agent/apps/store/bin/rustfs","server","--console-enable","/data/store"],"env":{"RUSTFS_ACCESS_KEY":"JPADMIN","RUSTFS_SECRET_KEY":"NewSecret-2026!"}}`
	r := httptest.NewRequest(http.MethodPut, "/api/nodes/n/services/store", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	d := captureAuditDetail(r)
	text := string(d.Request)
	if strings.Contains(text, "NewSecret-2026!") || !strings.Contains(text, "JPADMIN") || !strings.Contains(text, "RUSTFS_SECRET_KEY") {
		t.Fatalf("record: %s", text)
	}
}
