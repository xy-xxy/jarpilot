package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

const mcpTestAdmin = "child-admin-password"

type mcpTestServer struct {
	t       *testing.T
	fixture *childFixture
	h       http.Handler
}

// newMCPTestServer runs a controller with machines n1 (service "app") and n2,
// with MCP turned on.
func newMCPTestServer(t *testing.T) *mcpTestServer {
	t.Helper()
	f := newChildFixture(t)
	s := &mcpTestServer{t: t, fixture: f, h: f.srv.Config.Handler}
	s.settings(true, true)
	return s
}

func (s *mcpTestServer) settings(enabled, lanOnly bool) {
	s.t.Helper()
	body, _ := json.Marshal(map[string]bool{"enabled": enabled, "lan_only": lanOnly})
	if w := basicRequest(s.t, s.h, http.MethodPut, "/api/mcp", "admin", mcpTestAdmin, body); w.Code != http.StatusOK {
		s.t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
}

func (s *mcpTestServer) token(name, username string, readOnly bool) string {
	s.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "username": username, "read_only": readOnly})
	w := basicRequest(s.t, s.h, http.MethodPost, "/api/mcp/tokens", "admin", mcpTestAdmin, body)
	var out struct {
		Token string `json:"token"`
	}
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &out) != nil || !strings.HasPrefix(out.Token, mcpTokenPrefix) {
		s.t.Fatalf("token: %d %s", w.Code, w.Body.String())
	}
	return out.Token
}

// post sends one MCP message from a LAN address; headers are name/value pairs.
func (s *mcpTestServer) post(token, body string, headers ...string) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.postFrom("10.1.2.3:50000", token, body, headers...)
}

func (s *mcpTestServer) postFrom(remote, token, body string, headers ...string) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://ctl.example/mcp", strings.NewReader(body))
	r.RemoteAddr = remote
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w
}

type mcpTestReply struct {
	Result struct {
		ProtocolVersion   string            `json:"protocolVersion"`
		SupportedVersions []string          `json:"supportedVersions"`
		Tools             []map[string]any  `json:"tools"`
		Content           []json.RawMessage `json:"content"`
		IsError           bool              `json:"isError"`
		ResultType        string            `json:"resultType"`
	} `json:"result"`
	Error *rpcError `json:"error"`
}

func decodeMCP(t *testing.T, w *httptest.ResponseRecorder) mcpTestReply {
	t.Helper()
	var reply mcpTestReply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("reply %d %q: %v", w.Code, w.Body.String(), err)
	}
	return reply
}

// call runs a tool with the 2026-07-28 request metadata and returns its text.
func (s *mcpTestServer) call(token, tool string, args any) (string, bool) {
	s.t.Helper()
	params, _ := json.Marshal(map[string]any{"name": tool, "arguments": args,
		"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": mcpModernVersion}})
	w := s.post(token, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":`+string(params)+`}`,
		"MCP-Protocol-Version", mcpModernVersion, "Mcp-Method", "tools/call", "Mcp-Name", tool)
	reply := decodeMCP(s.t, w)
	if w.Code != http.StatusOK || reply.Error != nil || len(reply.Result.Content) != 1 || reply.Result.ResultType != "complete" {
		s.t.Fatalf("tools/call %s: %d %s", tool, w.Code, w.Body.String())
	}
	var content struct {
		Type, Text string
	}
	_ = json.Unmarshal(reply.Result.Content[0], &content)
	return content.Text, reply.Result.IsError
}

func TestMCPOffUntilEnabled(t *testing.T) {
	f := newChildFixture(t)
	s := &mcpTestServer{t: t, fixture: f, h: f.srv.Config.Handler}
	w := s.post("jpmcp_whatever", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "未开启") {
		t.Fatalf("disabled: %d %s", w.Code, w.Body.String())
	}
	// Only the super administrator manages MCP.
	if w := basicRequest(t, s.h, http.MethodGet, "/api/mcp", "admin", mcpTestAdmin, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"lan_only":true`) {
		t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
}

func TestMCPHandshakesAndVersions(t *testing.T) {
	s := newMCPTestServer(t)
	token := s.token("Claude Code", "admin", false)

	// Legacy clients: initialize negotiates, the notification is accepted.
	for requested, want := range map[string]string{"2025-06-18": "2025-06-18", "2024-11-05": "2024-11-05", "2030-01-01": mcpLegacyLatest} {
		w := s.post(token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+requested+`","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
		if reply := decodeMCP(t, w); w.Code != http.StatusOK || reply.Result.ProtocolVersion != want {
			t.Fatalf("initialize %s: %d %s", requested, w.Code, w.Body.String())
		}
	}
	if w := s.post(token, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Fatalf("notification: %d %q", w.Code, w.Body.String())
	}
	if w := s.post(token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "MCP-Protocol-Version", "2025-06-18"); w.Code != http.StatusOK || len(decodeMCP(t, w).Result.Tools) < 3 {
		t.Fatalf("legacy tools/list: %d %s", w.Code, w.Body.String())
	}

	// Current clients: per-request metadata and server/discover.
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`
	w := s.post(token, `{"jsonrpc":"2.0","id":"d","method":"server/discover","params":{`+meta+`}}`, "MCP-Protocol-Version", mcpModernVersion)
	if reply := decodeMCP(t, w); w.Code != http.StatusOK || len(reply.Result.SupportedVersions) == 0 || reply.Result.SupportedVersions[0] != mcpModernVersion {
		t.Fatalf("discover: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"cacheScope"`) || !strings.Contains(w.Body.String(), `"resultType":"complete"`) {
		t.Fatalf("discover fields: %s", w.Body.String())
	}
	w = s.post(token, `{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{`+meta+`}}`, "MCP-Protocol-Version", "2025-11-25")
	if reply := decodeMCP(t, w); w.Code != http.StatusBadRequest || reply.Error == nil || reply.Error.Code != rpcHeaderMismatch {
		t.Fatalf("header mismatch: %d %s", w.Code, w.Body.String())
	}
	w = s.post(token, `{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"1900-01-01"}}}`)
	if reply := decodeMCP(t, w); w.Code != http.StatusBadRequest || reply.Error == nil || reply.Error.Code != rpcBadVersion || !strings.Contains(w.Body.String(), `"requested":"1900-01-01"`) {
		t.Fatalf("unsupported version: %d %s", w.Code, w.Body.String())
	}
	w = s.post(token, `{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{`+meta+`}}`, "MCP-Protocol-Version", mcpModernVersion, "Mcp-Method", "tools/call")
	if reply := decodeMCP(t, w); w.Code != http.StatusBadRequest || reply.Error == nil || reply.Error.Code != rpcHeaderMismatch {
		t.Fatalf("method header mismatch: %d %s", w.Code, w.Body.String())
	}
	w = s.post(token, `{"jsonrpc":"2.0","id":6,"method":"sampling/whatever","params":{`+meta+`}}`, "MCP-Protocol-Version", mcpModernVersion)
	if reply := decodeMCP(t, w); w.Code != http.StatusNotFound || reply.Error == nil || reply.Error.Code != rpcMethodNotFound {
		t.Fatalf("unknown method: %d %s", w.Code, w.Body.String())
	}
	// No event stream, no sessions.
	r := httptest.NewRequest(http.MethodGet, "http://ctl.example/mcp", nil)
	r.RemoteAddr = "10.1.2.3:1"
	r.Header.Set("Authorization", "Bearer "+token)
	get := httptest.NewRecorder()
	s.h.ServeHTTP(get, r)
	if get.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", get.Code)
	}
	if w := s.post(token, `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`); w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "[") {
		t.Fatalf("batch: %d %s", w.Code, w.Body.String())
	}
}

func TestMCPTokensAndAccess(t *testing.T) {
	s := newMCPTestServer(t)
	token := s.token("运维助手", "admin", false)

	list := basicRequest(t, s.h, http.MethodGet, "/api/mcp", "admin", mcpTestAdmin, nil).Body.String()
	if strings.Contains(list, token) || strings.Contains(list, mcpTokenHash(token)) || !strings.Contains(list, token[len(token)-4:]) {
		t.Fatalf("listing leaks the token or omits its hint: %s", list)
	}
	if data, _ := os.ReadFile(s.fixture.api.mcp.path); strings.Contains(string(data), token) {
		t.Fatal("token stored in clear")
	}

	if w := s.post("jpmcp_wrong", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("wrong token: %d %s", w.Code, w.Body.String())
	}
	if w := s.postFrom("203.0.113.9:1", token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "局域网") {
		t.Fatalf("outside the LAN: %d %s", w.Code, w.Body.String())
	}
	s.settings(true, false)
	if w := s.postFrom("203.0.113.9:1", token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusOK {
		t.Fatalf("LAN limit off: %d %s", w.Code, w.Body.String())
	}
	s.settings(true, true)
	if w := s.post(token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Origin", "http://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site origin: %d %s", w.Code, w.Body.String())
	}

	// The same token works on the REST API, e.g. for curl uploads, but not on
	// MCP's own settings.
	rest := func(method, path, tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.example"+path, nil)
		r.RemoteAddr = "10.1.2.3:1"
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}
	if w := rest(http.MethodGet, "/api/nodes", token); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "app-01") {
		t.Fatalf("REST with token: %d %s", w.Code, w.Body.String())
	}
	if w := rest(http.MethodGet, "/api/mcp", token); w.Code != http.StatusForbidden {
		t.Fatalf("token reading MCP settings: %d %s", w.Code, w.Body.String())
	}
	if text, isError := s.call(token, "jarpilot_api", map[string]any{"method": "POST", "path": "/api/mcp/tokens", "body": map[string]any{"name": "x", "username": "admin"}}); !isError || !strings.Contains(text, "不能管理 MCP") {
		t.Fatalf("token minting tokens: %q", text)
	}

	// A token of a deleted account is revoked with it.
	create, _ := json.Marshal(map[string]string{"username": "ops1", "role": "operator", "password": "ops1-password-123"})
	if w := basicRequest(t, s.h, http.MethodPost, "/api/users", "admin", mcpTestAdmin, create); w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("create account: %d %s", w.Code, w.Body.String())
	}
	opsToken := s.token("ops", "ops1", false)
	if w := rest(http.MethodGet, "/api/nodes", opsToken); w.Code != http.StatusOK {
		t.Fatalf("operator token: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, s.h, http.MethodDelete, "/api/users/ops1", "admin", mcpTestAdmin, nil); w.Code != http.StatusOK {
		t.Fatalf("delete account: %d %s", w.Code, w.Body.String())
	}
	if w := rest(http.MethodGet, "/api/nodes", opsToken); w.Code != http.StatusUnauthorized {
		t.Fatalf("token of a deleted account: %d %s", w.Code, w.Body.String())
	}
	if list := basicRequest(t, s.h, http.MethodGet, "/api/mcp", "admin", mcpTestAdmin, nil).Body.String(); strings.Contains(list, `"ops1"`+`,"read_only"`) || strings.Count(list, `"hint"`) != 1 {
		t.Fatalf("token of the deleted account still listed: %s", list)
	}

	// Expired and revoked tokens stop working.
	store := s.fixture.api.mcp
	store.mu.Lock()
	past := time.Now().Add(-time.Minute)
	store.file.Tokens[0].ExpiresAt = &past
	store.mu.Unlock()
	if w := s.post(token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired: %d %s", w.Code, w.Body.String())
	}
	fresh := s.token("新令牌", "admin", false)
	views, _ := store.list()
	freshID := ""
	for _, view := range views {
		if view.Name == "新令牌" {
			freshID = view.ID
		}
	}
	if w := basicRequest(t, s.h, http.MethodDelete, "/api/mcp/tokens/"+freshID, "admin", mcpTestAdmin, nil); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	if w := s.post(fresh, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked: %d %s", w.Code, w.Body.String())
	}
	// Turning MCP off stops every token.
	other := s.token("另一个", "admin", false)
	s.settings(false, true)
	if w := s.post(other, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusForbidden {
		t.Fatalf("turned off: %d %s", w.Code, w.Body.String())
	}
}

func TestMCPToolsActAsTheAccount(t *testing.T) {
	s := newMCPTestServer(t)
	token := s.token("运维助手", "admin", false)

	text, isError := s.call(token, "jarpilot_api", map[string]any{"method": "GET", "path": "/api/nodes"})
	if isError || !strings.HasPrefix(text, "HTTP 200") || !strings.Contains(text, "app-01") {
		t.Fatalf("GET /api/nodes: %q", text)
	}
	text, isError = s.call(token, "jarpilot_api", map[string]any{"method": "POST", "path": "/api/nodes/n1/services/app/restart"})
	if isError || !strings.HasPrefix(text, "HTTP 200") {
		t.Fatalf("restart: %q", text)
	}
	if seen := strings.Join(s.fixture.seen(), ","); !strings.Contains(seen, "app") {
		t.Fatalf("agent did not get the restart: %s", seen)
	}
	audit := basicRequest(t, s.h, http.MethodGet, "/api/audit?n=20", "admin", mcpTestAdmin, nil).Body.String()
	if !strings.Contains(audit, "/api/nodes/n1/services/app/restart") || !strings.Contains(audit, `"via":"MCP · 运维助手"`) {
		t.Fatalf("audit does not name the token: %s", audit)
	}
	if text, isError := s.call(token, "jarpilot_api", map[string]any{"method": "GET", "path": "/api/../login"}); !isError {
		t.Fatalf("path outside the API accepted: %q", text)
	}
	if text, isError := s.call(token, "jarpilot_api", map[string]any{"method": "GET", "path": "/api/nodes/missing/services"}); !isError || !strings.Contains(text, "不存在") {
		t.Fatalf("missing machine: %q", text)
	}
	if text, isError := s.call(token, "jarpilot_api_reference", map[string]any{}); isError || !strings.Contains(text, "Conventions") {
		t.Fatalf("reference: %q", text)
	}

	// A read-only token reads but cannot change anything, and is not offered
	// the tools that only change things.
	readOnly := s.token("只读", "admin", true)
	if text, isError := s.call(readOnly, "jarpilot_api", map[string]any{"method": "GET", "path": "/api/nodes"}); isError || !strings.Contains(text, "app-01") {
		t.Fatalf("read-only GET: %q", text)
	}
	before := len(s.fixture.seen())
	if text, isError := s.call(readOnly, "jarpilot_api", map[string]any{"method": "POST", "path": "/api/nodes/n1/services/app/stop"}); !isError || !strings.Contains(text, "只读") {
		t.Fatalf("read-only stop: %q", text)
	}
	if len(s.fixture.seen()) != before {
		t.Fatal("a read-only token reached the agent")
	}
	w := s.post(readOnly, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, tool := range decodeMCP(t, w).Result.Tools {
		if tool["name"] == "jarpilot_upload" {
			t.Fatal("read-only token offered the upload tool")
		}
	}
}

func TestMCPTokenFollowsAccountPermissions(t *testing.T) {
	s := newMCPTestServer(t)
	create, _ := json.Marshal(map[string]string{"username": "dev1", "role": "developer", "password": "dev1-password-123"})
	if w := basicRequest(t, s.h, http.MethodPost, "/api/users", "admin", mcpTestAdmin, create); w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("create account: %d %s", w.Code, w.Body.String())
	}
	token := s.token("开发", "dev1", false)
	// A developer may not reboot machines or read the Server's settings.
	if text, isError := s.call(token, "jarpilot_api", map[string]any{"method": "POST", "path": "/api/nodes/n1/reboot"}); !isError || !strings.Contains(text, "HTTP 403") {
		t.Fatalf("developer reboot: %q", text)
	}
	if text, isError := s.call(token, "jarpilot_api", map[string]any{"method": "GET", "path": "/api/children"}); !isError {
		t.Fatalf("developer reading child servers: %q", text)
	}
}

// newMCPAgentServer runs a controller whose machine n1 answers service, log
// and terminal calls like an Agent, with MCP turned on.
func newMCPAgentServer(t *testing.T) (*mcpTestServer, *[]string) {
	t.Helper()
	api, handler, _ := newTestController(t, mcpTestAdmin)
	var mu sync.Mutex
	var seen []string
	reads := 0
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		mu.Lock()
		seen = append(seen, m.Action+":"+m.Name)
		var data string
		switch m.Action {
		case proto.ActionList:
			data = `[{"name":"app","state":"running","pid":42,"uptime_sec":60,"auto_start":true,"jar":"/opt/app/app.jar"},{"name":"worker","state":"failed","last_error":"boom","auto_start":true}]`
		case proto.ActionLogs:
			data = `{"lines":["started","ready"]}`
		case proto.ActionTerminalStart:
			data = `{"id":"0123456789abcdef0123456789abcdef"}`
		case proto.ActionTerminalRead:
			var read proto.TerminalReadPayload
			if json.Unmarshal(m.Payload, &read) == nil && read.Offset == terminalEndOffset {
				data = `{"output":"","offset":12,"done":true,"exit_code":3,"duration_ms":9}`
				break
			}
			reads++
			if reads == 1 {
				data = `{"output":"hello\n","offset":6,"exit_code":0,"duration_ms":5}`
			} else {
				data = `{"output":"world\n","offset":12,"done":true,"exit_code":3,"duration_ms":9}`
			}
		default:
			data = `{"result":"ok"}`
		}
		mu.Unlock()
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(data)}
			}
		}()
		return nil
	}
	t.Cleanup(api.hub.registerConn(proto.NodeInfo{ID: "n1", Name: "app-01", OS: "linux", Arch: "amd64", TerminalStream: true}, conn, "10.0.0.5"))
	// n3 went offline after reporting a running service.
	gone := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}, writeFn: func(*proto.Message) error { return nil }}
	api.hub.registerConn(proto.NodeInfo{ID: "n3", Name: "old-03", OS: "linux", Arch: "amd64"}, gone, "10.0.0.7")()
	api.hub.mu.Lock()
	api.hub.nodes["n1"].services = json.RawMessage(`[{"name":"app","state":"running"},{"name":"worker","state":"failed"}]`)
	api.hub.nodes["n3"].services = json.RawMessage(`[{"name":"legacy","state":"running"}]`)
	api.hub.mu.Unlock()
	s := &mcpTestServer{t: t, h: handler}
	s.settings(true, true)
	return s, &seen
}

func TestMCPTaskTools(t *testing.T) {
	s, seen := newMCPAgentServer(t)
	token := s.token("运维助手", "admin", false)

	text, isError := s.call(token, "jarpilot_list_machines", map[string]any{})
	if isError || !strings.Contains(text, `"id": "n1"`) || !strings.Contains(text, `"services_running": 1`) || !strings.Contains(text, "worker(failed)") {
		t.Fatalf("machines: %s", text)
	}
	if text, _ := s.call(token, "jarpilot_list_machines", map[string]any{"filter": "old-03"}); !strings.Contains(text, `"online": false`) || !strings.Contains(text, "离线前最后一次上报") {
		t.Fatalf("offline machine's last report not marked: %s", text)
	}
	if text, _ := s.call(token, "jarpilot_list_machines", map[string]any{"filter": "nothing-like-this"}); !strings.Contains(text, `"count": 0`) {
		t.Fatalf("filtered machines: %s", text)
	}
	// Machines can be named by name as well as by ID.
	text, isError = s.call(token, "jarpilot_list_services", map[string]any{"machine": "app-01"})
	if isError || !strings.Contains(text, `"last_error": "boom"`) || !strings.Contains(text, "/opt/app/app.jar") {
		t.Fatalf("services: %s", text)
	}
	if text, isError := s.call(token, "jarpilot_list_services", map[string]any{"machine": "nope"}); !isError || !strings.Contains(text, "没有找到机器") {
		t.Fatalf("unknown machine: %s", text)
	}
	if text, isError := s.call(token, "jarpilot_service_control", map[string]any{"machine": "n1", "service": "app", "action": "restart"}); isError || !strings.Contains(text, "已重启") {
		t.Fatalf("restart: %s", text)
	}
	if text, isError := s.call(token, "jarpilot_service_logs", map[string]any{"machine": "n1", "service": "app", "lines": 50}); isError || text != "started\nready" {
		t.Fatalf("logs: %q", text)
	}
	text, isError = s.call(token, "jarpilot_run_command", map[string]any{"machine": "n1", "command": "echo hello; echo world; exit 3", "wait_seconds": 5})
	if !isError || !strings.Contains(text, "退出码 3") || !strings.Contains(text, "hello\nworld\n") {
		t.Fatalf("command: %s", text)
	}
	joined := strings.Join(*seen, ",")
	for _, want := range []string{"restart:app", "logs:app", "terminal_start:", "terminal_read:"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("agent calls %s miss %s", joined, want)
		}
	}
	// Only the account that started a command reads it.
	if text, isError := s.call(token, "jarpilot_command_output", map[string]any{"machine": "n1", "command_id": "ffffffffffffffffffffffffffffffff", "offset": 0, "wait_seconds": 0}); !isError || !strings.Contains(text, "不是由当前账号执行") {
		t.Fatalf("someone else's command: %s", text)
	}
	// A read-only token neither sees nor runs the tools that change things.
	readOnly := s.token("只读", "admin", true)
	if text, _ := s.call(readOnly, "jarpilot_list_services", map[string]any{"machine": "n1"}); !strings.Contains(text, "worker") {
		t.Fatalf("read-only services: %s", text)
	}
	w := s.post(readOnly, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"jarpilot_run_command","arguments":{"machine":"n1","command":"id"}}}`)
	if reply := decodeMCP(t, w); reply.Error == nil {
		t.Fatalf("read-only token ran a command: %s", w.Body.String())
	}
}

func TestReadOnlyPostOnlyReads(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		want       bool
	}{
		{"/api/nodes/n1/services/app/files/read", `{"path":"a.yml"}`, true},
		{"/api/nodes/n1/services/app/files/write", `{"path":"a.yml","content":""}`, false},
		{"/api/nodes/a1b2c3d4~n9/nginx/read", `{"path":"/etc/nginx/nginx.conf"}`, true},
		{"/api/nodes/n1/nginx/read", `{"path":"\\\\10.0.0.66\\share\\nginx.conf"}`, false},
		{"/api/nodes/n1/services/app/files/read", `{"path":"//10.0.0.66/share/a.yml"}`, false},
		{"/api/nodes/n1/services/app/files/read", `{"path":"a.yml"}{"path":"b"}`, false},
		// Reading arbitrary machine files, checking a JAR (which runs java
		// from the given java_home) and inspecting processes are not offered.
		{"/api/nodes/n1/machine-files", `{"op":"list","path":"/opt"}`, false},
		{"/api/nodes/n1/machine-files", `{"op":"read","path":"/etc/hosts"}`, false},
		{"/api/nodes/n1/jar-preflight", `{"name":"p","jar":"/opt/a.jar","java_home":"\\\\10.0.0.66\\share"}`, false},
		{"/api/nodes/n1/existing-service/inspect", `{"pid":1}`, false},
		{"/api/nodes/n1/db/main/query", `{"sql":"select 1"}`, false},
		{"/api/nodes/n1/services/app/stop", ``, false},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://ctl.example"+tc.path, strings.NewReader(tc.body))
		if got := readOnlyPost(r); got != tc.want {
			t.Fatalf("%s %s: %v", tc.path, tc.body, got)
		}
		// The body is still there for the handler.
		if data, _ := io.ReadAll(r.Body); string(data) != tc.body {
			t.Fatalf("%s: body became %q", tc.path, data)
		}
	}
}

// Findings of the security review: what a token may not do whatever its
// account may, and how its use is limited.
func TestMCPTokenLimits(t *testing.T) {
	s := newMCPTestServer(t)
	full := s.token("可操作", "admin", false)
	readOnly := s.token("只读", "admin", true)
	rest := func(method, path, tok string, body string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.example"+path, strings.NewReader(body))
		r.RemoteAddr = "10.1.2.3:1"
		r.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		for i := 0; i+1 < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}
	// The backup holds the Agent token and child passwords: no token gets it.
	for _, tok := range []string{readOnly, full} {
		if w := rest(http.MethodGet, "/api/server/backup", tok, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "备份") {
			t.Fatalf("backup by token: %d %s", w.Code, w.Body.String())
		}
	}
	if text, isError := s.call(readOnly, "jarpilot_api", map[string]any{"method": "GET", "path": "/api/server/backup"}); !isError || !strings.Contains(text, "备份") {
		t.Fatalf("backup through the tool: %q", text)
	}
	// Account changes stay in the browser; reading accounts does not.
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/users/admin/reset", `{"password":"taken-over-123456"}`},
		{http.MethodPost, "/api/users", `{"username":"evil","role":"admin","password":"evil-password-123"}`},
		{http.MethodPut, "/api/roles/developer", `{}`},
	} {
		if w := rest(c.method, c.path, full, c.body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "账号") {
			t.Fatalf("%s %s by token: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	if w := basicRequest(t, s.h, http.MethodGet, "/api/me", "admin", mcpTestAdmin, nil); w.Code != http.StatusOK {
		t.Fatal("the owner's password stopped working")
	}
	if w := rest(http.MethodGet, "/api/users", full, ""); w.Code != http.StatusOK {
		t.Fatalf("reading accounts by token: %d %s", w.Code, w.Body.String())
	}
	// Browser-only proxies and consoles.
	if w := rest(http.MethodPost, "/api/nodes/n1/web-proxy", full, `{}`); w.Code != http.StatusForbidden {
		t.Fatalf("web proxy by token: %d %s", w.Code, w.Body.String())
	}
	// A read-only token reads no machine files and checks no JARs.
	if w := rest(http.MethodGet, "/api/nodes/n1/machine-files/download?path=/etc/shadow", readOnly, ""); w.Code != http.StatusForbidden {
		t.Fatalf("read-only machine file download: %d %s", w.Code, w.Body.String())
	}
	before := len(s.fixture.seen())
	if w := rest(http.MethodPost, "/api/nodes/n1/jar-preflight", readOnly, `{"name":"p","jar":"/opt/a.jar","java_home":"\\\\10.0.0.66\\share"}`); w.Code != http.StatusForbidden {
		t.Fatalf("read-only jar-preflight: %d %s", w.Code, w.Body.String())
	}
	if len(s.fixture.seen()) != before {
		t.Fatal("a read-only token reached the agent")
	}

	// Forwarding headers from a peer that is not a trusted proxy say nothing
	// trustworthy about the client: not LAN.
	if w := s.post(full, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "X-Forwarded-For", "203.0.113.9"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "trusted_proxies") {
		t.Fatalf("proxied client: %d %s", w.Code, w.Body.String())
	}
	trusted := []string{"10.0.0.1"}
	for _, c := range []struct {
		remote, forwarded, want string
	}{
		{"10.1.2.3:1", "", "10.1.2.3"},
		{"127.0.0.1:1", "203.0.113.9", ""},
		{"10.0.0.1:1", "203.0.113.9", "203.0.113.9"},
		{"10.0.0.1:1", "192.168.1.5, 10.0.0.1", "192.168.1.5"},
		{"10.0.0.1:1", "", ""},
		{"10.0.0.1:1", "1.2.3.4:5678", ""},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://ctl.example/mcp", nil)
		r.RemoteAddr = c.remote
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := mcpClientAddress(r, trusted); got != c.want {
			t.Fatalf("%s via %q: %q, want %q", c.remote, c.forwarded, got, c.want)
		}
	}

	// Leaving out a setting keeps it.
	if w := basicRequest(t, s.h, http.MethodPut, "/api/mcp", "admin", mcpTestAdmin, []byte(`{"enabled":true}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"lan_only":true`) {
		t.Fatalf("partial settings: %d %s", w.Code, w.Body.String())
	}

	// Batches answer each element.
	w := s.post(full, `[{"jsonrpc":"2.0","id":1,"method":"ping"},42]`)
	if body := w.Body.String(); w.Code != http.StatusOK || strings.Count(body, `"jsonrpc"`) != 2 || !strings.Contains(body, `"code":-32600`) {
		t.Fatalf("batch with a bad element: %d %s", w.Code, body)
	}

	// A revoked token stops between the requests of one call.
	views, _ := s.fixture.api.mcp.list()
	var id string
	for _, v := range views {
		if v.Name == "可操作" {
			id = v.ID
		}
	}
	call := &mcpCall{api: s.fixture.api, http: httptest.NewRequest(http.MethodPost, "http://ctl.example/mcp", nil),
		who: principal{Username: "admin", Role: "admin", RoleID: "admin", MCPToken: id, MCPName: "可操作"}}
	if _, err := call.do(http.MethodGet, "/api/nodes", nil, ""); err != nil {
		t.Fatalf("valid token: %v", err)
	}
	if _, err := s.fixture.api.mcp.delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := call.do(http.MethodGet, "/api/nodes", nil, ""); err == nil {
		t.Fatal("a revoked token kept acting within a call")
	}
}

// Valid tokens do not clear password failures from the same address, and
// password typos do not lock out tokens.
func TestMCPTokensHaveTheirOwnLoginLimit(t *testing.T) {
	s := newMCPTestServer(t)
	token := s.token("限流", "admin", false)
	basic := func(password string) int {
		r := httptest.NewRequest(http.MethodGet, "http://ctl.example/api/me", nil)
		r.RemoteAddr = "10.1.2.3:1"
		r.SetBasicAuth("admin", password)
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w.Code
	}
	locked := false
	for i := 0; i < authFailureLimit+2; i++ {
		if basic("wrong-password") == http.StatusTooManyRequests {
			locked = true
			break
		}
		if w := s.post(token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusOK {
			t.Fatalf("token refused after password typos: %d %s", w.Code, w.Body.String())
		}
	}
	if !locked || basic(mcpTestAdmin) != http.StatusTooManyRequests {
		t.Fatal("valid token calls reset the password lockout")
	}
}

func TestMCPRecorderStopsLargeResponses(t *testing.T) {
	rec := &mcpRecorder{status: http.StatusOK, header: http.Header{}}
	chunk := make([]byte, 1<<20)
	var err error
	for i := 0; i < 20 && err == nil; i++ {
		_, err = rec.Write(chunk)
	}
	if err == nil || !rec.full || rec.body.Len() != mcpCaptureLimit {
		t.Fatalf("recorder kept writing: err=%v full=%v len=%d", err, rec.full, rec.body.Len())
	}
	if text := httpResult(rec)["content"].([]any)[0].(map[string]any)["text"].(string); !strings.Contains(text, "超过") {
		t.Fatalf("result does not say it was cut: %.200s", text)
	}
}

// The operation record shows what an assistant did: each call that only
// read once, under the tool and path; changes by their own requests; and
// refusals. All carry the token's name.
func TestMCPCallsInOperationRecord(t *testing.T) {
	s, _ := newMCPAgentServer(t)
	token := s.token("运维助手", "admin", false)
	audit := func() []AuditEntry {
		w := basicRequest(t, s.h, http.MethodGet, "/api/audit?n=100", "admin", mcpTestAdmin, nil)
		var out struct {
			Entries []AuditEntry `json:"entries"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("audit: %d %s", w.Code, w.Body.String())
		}
		return out.Entries
	}
	mcpEntries := func() []AuditEntry {
		var out []AuditEntry
		for _, e := range audit() {
			if e.Via != "" {
				out = append(out, e)
			}
		}
		return out
	}
	s.call(token, "jarpilot_list_services", map[string]any{"machine": "app-01"})
	entries := mcpEntries()
	if len(entries) != 1 || entries[0].Method != "MCP" || entries[0].Tool != "列出机器上的服务" || entries[0].Path != "/api/nodes/n1/services" ||
		entries[0].Via != "MCP · 运维助手" || entries[0].Status != http.StatusOK || entries[0].IP != "10.1.2.3" {
		t.Fatalf("read call recorded as %+v", entries)
	}
	// Reading the built-in reference touches nothing on the Server.
	s.call(token, "jarpilot_api_reference", map[string]any{})
	if n := len(mcpEntries()); n != 1 {
		t.Fatalf("reference lookup recorded: %d entries", n)
	}
	// A change is recorded once, by its request.
	s.call(token, "jarpilot_service_control", map[string]any{"machine": "n1", "service": "app", "action": "restart"})
	entries = mcpEntries()
	if len(entries) != 2 {
		t.Fatalf("restart recorded %d times: %+v", len(entries)-1, entries)
	}
	var restart *AuditEntry
	for i := range entries {
		if entries[i].Path == "/api/nodes/n1/services/app/restart" {
			restart = &entries[i]
		}
	}
	if restart == nil || restart.Method != http.MethodPost || restart.Via != "MCP · 运维助手" {
		t.Fatalf("restart not recorded with its token: %+v", entries)
	}
	// A refused attempt is recorded as refused.
	s.call(token, "jarpilot_api", map[string]any{"method": "GET", "path": "/api/server/backup"})
	entries = mcpEntries()
	last := entries[0] // newest first
	if len(entries) != 3 || last.Path != "/api/server/backup" || last.Status != http.StatusForbidden || last.Method != "MCP" {
		t.Fatalf("refusal not recorded: %+v", entries)
	}
	// Browser and Basic requests carry no MCP mark.
	basicRequest(t, s.h, http.MethodPost, "/api/nodes/n1/services/app/stop", "admin", mcpTestAdmin, nil)
	for _, e := range audit() {
		if e.Path == "/api/nodes/n1/services/app/stop" && e.Via != "" {
			t.Fatalf("a password request marked as MCP: %+v", e)
		}
	}
}

func TestOperationsShowMCPSource(t *testing.T) {
	tracker := newOperationTracker()
	r := httptest.NewRequest(http.MethodPost, "http://ctl.example/api/nodes/n1/services/app/restart", nil)
	_, id := tracker.begin(r, principal{Username: "admin", Role: "admin", MCPToken: "t1", MCPName: "运维助手"}, "10.1.2.3")
	_, plain := tracker.begin(r, principal{Username: "admin", Role: "admin"}, "10.1.2.3")
	views := map[string]string{}
	for _, v := range tracker.snapshot() {
		views[v.ID] = v.Via
	}
	if views[id] != "MCP · 运维助手" || views[plain] != "" {
		t.Fatalf("operation sources: %v", views)
	}
}

// The guide on the MCP card is the super administrator's, like the rest of
// /api/mcp, and names every tool, so that it is updated with them.
func TestMCPGuide(t *testing.T) {
	s := newMCPTestServer(t)
	w := basicRequest(t, s.h, http.MethodGet, "/api/mcp/guide", "admin", mcpTestAdmin, nil)
	var out struct {
		Markdown string `json:"markdown"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || !strings.HasPrefix(out.Markdown, "# JarPilot MCP 调用说明") {
		t.Fatalf("guide: %d %.200s", w.Code, w.Body.String())
	}
	for _, tool := range mcpTools {
		if !strings.Contains(out.Markdown, " "+tool.name+"（"+tool.title+"）\n") {
			t.Errorf("guide lacks a section for %s（%s）", tool.name, tool.title)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "http://ctl.example/api/mcp/guide", nil)
	r.RemoteAddr = "10.1.2.3:1"
	r.Header.Set("Authorization", "Bearer "+s.token("guide", "admin", false))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("token reading the guide: %d %s", rec.Code, rec.Body.String())
	}
}
