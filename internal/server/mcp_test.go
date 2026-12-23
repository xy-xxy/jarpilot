package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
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
			data = `[{"name":"app","state":"running","pid":42,"uptime_sec":60,"auto_start":true,"jar":"/opt/app/app.jar","backend_updated_at":1797584445000,"frontend_updated_at":1797584500000,"web_updated_at":{"/opt/app/web":1797584500000}},{"name":"worker","state":"failed","last_error":"boom","auto_start":true}]`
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
	// The backend and frontend last-update times reach MCP clients.
	if !strings.Contains(text, `"backend_updated_at": 1797584445000`) || !strings.Contains(text, `"frontend_updated_at": 1797584500000`) {
		t.Fatalf("services miss update times: %s", text)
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

func TestMCPDBQueryLargeSQLAndAuditCap(t *testing.T) {
	s := newMCPTestServer(t)
	var mu sync.Mutex
	var receivedQueries []string
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionDBQuery || m.Action == proto.ActionDBBatch {
			var q proto.DBQueryPayload
			if err := json.Unmarshal(m.Payload, &q); err == nil {
				mu.Lock()
				receivedQueries = append(receivedQueries, q.Query)
				mu.Unlock()
			}
		}
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(`{"columns":["id"],"rows":[["1"]],"truncated":false}`)}
			}
		}()
		return nil
	}
	s.fixture.hub.mu.Lock()
	s.fixture.hub.nodes["n1"].conn = conn
	s.fixture.hub.mu.Unlock()

	token := s.token("数据库助手", "admin", false)
	refText, isError := s.call(token, "jarpilot_api_reference", map[string]any{"search": "db/{name}/query"})
	if isError || !strings.Contains(refText, "1 MiB") || !strings.Contains(refText, "2–200") {
		t.Fatalf("db query reference not updated: %q", refText)
	}

	largeSQL := "SELECT id FROM orders WHERE note = '" + strings.Repeat("A", 200<<10) + "'"
	text, isError := s.call(token, "jarpilot_api", map[string]any{
		"method": "POST",
		"path":   "/api/nodes/n1/db/main/query",
		"body":   map[string]any{"query": largeSQL},
	})
	if isError || !strings.HasPrefix(text, "HTTP 200") {
		t.Fatalf("200 KiB SQL via MCP failed: %q", text)
	}
	mu.Lock()
	gotCount := len(receivedQueries)
	var gotQuery string
	if gotCount > 0 {
		gotQuery = receivedQueries[0]
	}
	mu.Unlock()
	if gotCount != 1 || gotQuery != largeSQL {
		t.Fatalf("agent received %d queries (len=%d, want %d)", gotCount, len(gotQuery), len(largeSQL))
	}

	// Oversized (> 1 MiB) SQL must return HTTP 400 and never reach the Agent.
	oversizedSQL := "SELECT '" + strings.Repeat("B", maxDBQueryBytes) + "'"
	text, isError = s.call(token, "jarpilot_api", map[string]any{
		"method": "POST",
		"path":   "/api/nodes/n1/db/main/query",
		"body":   map[string]any{"query": oversizedSQL},
	})
	if !isError || !strings.HasPrefix(text, "HTTP 400") || !strings.Contains(text, "1 MiB") {
		t.Fatalf("oversized SQL (>1 MiB) response: isError=%v text=%q", isError, text)
	}
	mu.Lock()
	afterOversized := len(receivedQueries)
	mu.Unlock()
	if afterOversized != 1 {
		t.Fatalf("oversized SQL reached agent (%d calls)", afterOversized)
	}

	// Verify audit entry safely truncates > 64 KiB SQL to auditSQLLimit with total byte suffix.
	auditResp := basicRequest(t, s.h, http.MethodGet, "/api/audit?n=10", "admin", mcpTestAdmin, nil)
	var auditOut struct {
		Entries []AuditEntry `json:"entries"`
	}
	if auditResp.Code != http.StatusOK || json.Unmarshal(auditResp.Body.Bytes(), &auditOut) != nil {
		t.Fatalf("audit: %d %s", auditResp.Code, auditResp.Body.String())
	}
	var found200K *AuditEntry
	wantSuffix := fmt.Sprintf("…（共 %d 字节）", len(largeSQL))
	for i := range auditOut.Entries {
		e := &auditOut.Entries[i]
		if e.Path == "/api/nodes/n1/db/main/query" && e.Status == http.StatusOK {
			found200K = e
			break
		}
	}
	if found200K == nil || found200K.Via != "MCP · 数据库助手" {
		t.Fatalf("missing 200 KiB SQL audit entry in %+v", auditOut.Entries)
	}
	if !strings.HasPrefix(found200K.Command, largeSQL[:auditSQLLimit]) || !strings.HasSuffix(found200K.Command, wantSuffix) {
		t.Fatalf("unexpected truncated audit command (len=%d): prefix=%v suffix=%q",
			len(found200K.Command), strings.HasPrefix(found200K.Command, largeSQL[:auditSQLLimit]), found200K.Command[len(found200K.Command)-40:])
	}
}

func TestMCPLargeUploadToolAndTickets(t *testing.T) {
	s := newMCPTestServer(t)
	s.fixture.hub.mu.Lock()
	s.fixture.hub.nodes["n1"].info.SafeDeploy = true
	s.fixture.hub.nodes["n1"].info.ControlFiles = true
	s.fixture.hub.nodes["n1"].info.BackupNotes = true
	origWrite := s.fixture.hub.nodes["n1"].conn.writeFn
	conn := s.fixture.hub.nodes["n1"].conn
	s.fixture.hub.mu.Unlock()
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionList {
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[m.ID]
				delete(conn.pending, m.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(`[{"name":"app","state":"running"}]`)}
				}
			}()
			return nil
		}
		return origWrite(m)
	}

	fullToken := s.token("发布助手", "admin", false)
	readOnlyToken := s.token("只读助手", "admin", true)

	// 1. tools/list shows jarpilot_large_upload to writable tokens and hides it from read-only tokens.
	hasLargeTool := func(tok string) bool {
		w := s.post(tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "MCP-Protocol-Version", "2025-11-25")
		for _, tool := range decodeMCP(t, w).Result.Tools {
			if tool["name"] == "jarpilot_large_upload" {
				return true
			}
		}
		return false
	}
	if !hasLargeTool(fullToken) {
		t.Fatal("writable token did not see jarpilot_large_upload in tools/list")
	}
	if hasLargeTool(readOnlyToken) {
		t.Fatal("read-only token saw jarpilot_large_upload in tools/list")
	}

	// Generic template mode (no target path or machine+service).
	genericText, isError := s.call(fullToken, "jarpilot_large_upload", map[string]any{})
	if isError || !strings.Contains(genericText, "大文件直接上传") || strings.Contains(genericText, fullToken) || strings.Contains(genericText, "jpupl_") {
		t.Fatalf("generic large upload output: isError=%v text=%q", isError, genericText)
	}

	// 2. machine + service mode and explicit path mode: no permanent jpmcp_ leak, fields precede file=@...
	jarPrompt, isError := s.call(fullToken, "jarpilot_large_upload", map[string]any{
		"machine":    "app-01",
		"service":    "app",
		"local_file": "./target/app.jar",
		"verify":     true,
		"fields":     map[string]any{"note": "v2.0"},
	})
	if isError {
		t.Fatalf("jarpilot_large_upload(machine+service) error: %s", jarPrompt)
	}
	if strings.Contains(jarPrompt, fullToken) {
		t.Fatalf("large upload prompt leaked permanent jpmcp_ token: %s", jarPrompt)
	}
	if !strings.Contains(jarPrompt, "大文件直接上传") || !strings.Contains(jarPrompt, `"http://ctl.example/api/nodes/n1/services/app/jar?restart=1&verify=1"`) {
		t.Fatalf("unexpected jar upload prompt URL/header: %s", jarPrompt)
	}
	noteIdx := strings.Index(jarPrompt, `-F "note=v2.0"`)
	fileIdx := strings.Index(jarPrompt, `-F "file=@./target/app.jar"`)
	if noteIdx < 0 || fileIdx < 0 || noteIdx >= fileIdx {
		t.Fatalf("form fields must appear before file part: %s", jarPrompt)
	}
	ticketRe := regexp.MustCompile(`jpupl_[A-Za-z0-9_-]+`)
	jarTicket := ticketRe.FindString(jarPrompt)
	if jarTicket == "" {
		t.Fatalf("missing jpupl_ ticket in prompt: %s", jarPrompt)
	}

	filePrompt, isError := s.call(fullToken, "jarpilot_large_upload", map[string]any{
		"path":       "/api/nodes/n1/services/app/file",
		"local_file": "application.yml",
		"fields":     map[string]any{"path": "config/application.yml"},
	})
	if isError || !strings.Contains(filePrompt, `"http://ctl.example/api/nodes/n1/services/app/file"`) || strings.Contains(filePrompt, fullToken) {
		t.Fatalf("jarpilot_large_upload(path) failed: %s", filePrompt)
	}

	// 3. Direct multipart upload AND chunked staged upload using the minted jpupl_ ticket both succeed and record MCP via.
	buildMultipart := func(note string, content []byte) (*bytes.Buffer, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("note", note)
		fw, _ := mw.CreateFormFile("file", "app.jar")
		_, _ = fw.Write(content)
		_ = mw.Close()
		return &buf, mw.FormDataContentType()
	}
	sendBearer := func(method, target, tok, contentType string, body io.Reader, extraHeaders ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.example"+target, body)
		r.RemoteAddr = "10.1.2.3:50000"
		r.Header.Set("Authorization", "Bearer "+tok)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		for i := 0; i+1 < len(extraHeaders); i += 2 {
			r.Header.Set(extraHeaders[i], extraHeaders[i+1])
		}
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}

	mpBody, mpType := buildMultipart("direct-curl", []byte("PK\x03\x04fake-jar-bytes"))
	if w := sendBearer(http.MethodPost, "/api/nodes/n1/services/app/jar?restart=1", jarTicket, mpType, mpBody); w.Code != http.StatusOK {
		t.Fatalf("multipart upload with jpupl_ ticket failed: %d %s", w.Code, w.Body.String())
	}

	// Staged upload (init -> chunk -> commit) with the same jpupl_ ticket on the same target path.
	stagedBytes := []byte("PK\x03\x04staged-jar-payload")
	initW := sendBearer(http.MethodPost, "/api/nodes/n1/services/app/jar?restart=1&upload_stage=init", jarTicket, "application/json",
		strings.NewReader(fmt.Sprintf(`{"size":%d,"filename":"app.jar","fields":{"note":"staged-curl"}}`, len(stagedBytes))))
	var initReply struct {
		UploadID string `json:"upload_id"`
	}
	if initW.Code != http.StatusCreated || json.Unmarshal(initW.Body.Bytes(), &initReply) != nil || initReply.UploadID == "" {
		t.Fatalf("staged upload init with jpupl_ ticket: %d %s", initW.Code, initW.Body.String())
	}
	chunkW := sendBearer(http.MethodPost, "/api/nodes/n1/services/app/jar?restart=1&upload_stage=chunk",
		jarTicket, "application/octet-stream", bytes.NewReader(stagedBytes),
		"X-JarPilot-Upload-ID", initReply.UploadID, "X-JarPilot-Chunk-Index", "0")
	if chunkW.Code != http.StatusOK {
		t.Fatalf("staged upload chunk with jpupl_ ticket: %d %s", chunkW.Code, chunkW.Body.String())
	}
	commitW := sendBearer(http.MethodPost, "/api/nodes/n1/services/app/jar?restart=1", jarTicket, "application/json",
		strings.NewReader("{}"), "X-JarPilot-Staged-Upload", initReply.UploadID)
	if commitW.Code != http.StatusOK {
		t.Fatalf("staged upload commit with jpupl_ ticket: %d %s", commitW.Code, commitW.Body.String())
	}

	auditResp := basicRequest(t, s.h, http.MethodGet, "/api/audit?n=20", "admin", mcpTestAdmin, nil)
	if !strings.Contains(auditResp.Body.String(), `"via":"MCP · 发布助手"`) {
		t.Fatalf("upload via jpupl_ ticket missing MCP token attribution in audit: %s", auditResp.Body.String())
	}

	// 4. Security boundaries: /mcp, non-upload endpoints, other upload paths, unauthorized roles/hidden nodes, and revoked parent token.
	if w := s.post(jarTicket, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("jpupl_ ticket accepted on /mcp: %d %s", w.Code, w.Body.String())
	}
	if w := sendBearer(http.MethodGet, "/api/nodes", jarTicket, "", nil); w.Code != http.StatusForbidden {
		t.Fatalf("jpupl_ ticket accepted on GET /api/nodes: %d %s", w.Code, w.Body.String())
	}
	if w := sendBearer(http.MethodPost, "/api/nodes/n1/terminal", jarTicket, "application/json", strings.NewReader(`{"command":"id"}`)); w.Code != http.StatusForbidden {
		t.Fatalf("jpupl_ ticket accepted on terminal endpoint: %d %s", w.Code, w.Body.String())
	}
	otherBody, otherType := buildMultipart("other", []byte("x"))
	if w := sendBearer(http.MethodPost, "/api/nodes/n1/services/app/file", jarTicket, otherType, otherBody); w.Code != http.StatusForbidden {
		t.Fatalf("jpupl_ ticket accepted on a different upload path: %d %s", w.Code, w.Body.String())
	}

	// Low-privilege or scoped account checks: must refuse and not mint a ticket.
	createDev, _ := json.Marshal(map[string]string{"username": "devlim", "role": "developer", "password": "devlim-password-123"})
	if w := basicRequest(t, s.h, http.MethodPost, "/api/users", "admin", mcpTestAdmin, createDev); w.Code != http.StatusCreated {
		t.Fatalf("create devlim: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, s.h, http.MethodPut, "/api/users/devlim/nodes", "admin", mcpTestAdmin, []byte(`{"all_nodes":false,"node_ids":["n1"]}`)); w.Code != http.StatusOK {
		t.Fatalf("grant devlim n1: %d %s", w.Code, w.Body.String())
	}
	devToken := s.token("受限开发", "devlim", false)
	// Developer lacks system-packages (machine.terminal) permission on n1.
	if msg, isError := s.call(devToken, "jarpilot_large_upload", map[string]any{"path": "/api/nodes/n1/system-packages/preflight"}); !isError || strings.Contains(msg, "jpupl_") {
		t.Fatalf("developer minted ticket for forbidden system-packages upload: isError=%v msg=%q", isError, msg)
	}
	// Developer cannot see hidden node n2.
	if msg, isError := s.call(devToken, "jarpilot_large_upload", map[string]any{"path": "/api/nodes/n2/services/app/jar"}); !isError || strings.Contains(msg, "jpupl_") {
		t.Fatalf("scoped account minted ticket for hidden node n2: isError=%v msg=%q", isError, msg)
	}
	// Non-upload endpoint rejected.
	if msg, isError := s.call(fullToken, "jarpilot_large_upload", map[string]any{"path": "/api/nodes/n1/services/app/restart"}); !isError || strings.Contains(msg, "jpupl_") {
		t.Fatalf("non-upload path minted ticket: isError=%v msg=%q", isError, msg)
	}

	// 5. jarpilot_upload fallback when content is omitted or exceeds 16 MiB returns ready-to-run curl command.
	emptyFallback, isError := s.call(fullToken, "jarpilot_upload", map[string]any{
		"path":     "/api/nodes/n1/services/app/jar?restart=1",
		"filename": "big-service.jar",
		"fields":   map[string]any{"note": "missing-body"},
	})
	if !isError || !strings.Contains(emptyFallback, "大文件直接上传") || !strings.Contains(emptyFallback, "jpupl_") || !strings.Contains(emptyFallback, "big-service.jar") {
		t.Fatalf("empty jarpilot_upload did not include curl fallback: %q", emptyFallback)
	}
	tooBigB64 := base64.StdEncoding.EncodeToString(make([]byte, maxMCPUpload+16))
	bigFallback, isError := s.call(fullToken, "jarpilot_upload", map[string]any{
		"path":           "/api/nodes/n1/services/app/jar?restart=1",
		"filename":       "huge.jar",
		"content_base64": tooBigB64,
	})
	if !isError || !strings.Contains(bigFallback, "大文件直接上传") || !strings.Contains(bigFallback, "jpupl_") || strings.Contains(bigFallback, fullToken) {
		t.Fatalf(">16MiB jarpilot_upload did not include safe curl fallback: %q", bigFallback)
	}

	// 6. Malicious local_file / fields: newlines rejected; $(...), backticks, quotes and @file safely neutralized.
	if msg, isError := s.call(fullToken, "jarpilot_large_upload", map[string]any{
		"machine":    "n1",
		"service":    "app",
		"local_file": "bad.jar\nrm -rf /",
	}); !isError {
		t.Fatalf("newline in local_file accepted: %q", msg)
	}
	trickyPrompt, isError := s.call(fullToken, "jarpilot_large_upload", map[string]any{
		"machine":    "n1",
		"service":    "app",
		"local_file": "a$(touch /tmp/pwn)`id`\"';type=text/plain.jar",
		"fields": map[string]any{
			"note": "$(whoami) 'quoted' \"dbl\"",
			"ref":  "@/etc/passwd",
		},
	})
	if isError {
		t.Fatalf("tricky shell characters should be safely quoted, got error: %s", trickyPrompt)
	}
	if !strings.Contains(trickyPrompt, `--form-string 'ref=@/etc/passwd'`) || !strings.Contains(trickyPrompt, `--form-string 'note=$(whoami) '\''quoted'\'' "dbl"'`) {
		t.Fatalf("unsafe form field quoting in curl output: %s", trickyPrompt)
	}
	if !strings.Contains(trickyPrompt, `-F 'file=@"a$(touch /tmp/pwn)`+"`id`"+`\"'\'';type=text/plain.jar"'`) {
		t.Fatalf("unsafe local_file quoting in curl output: %s", trickyPrompt)
	}

	// HTTPS PublicURL adds https:// base and self-signed CA hint.
	s.fixture.api.cfg.PublicURL = "https://192.168.2.2:7700"
	httpsPrompt, isError := s.call(fullToken, "jarpilot_large_upload", map[string]any{"machine": "n1", "service": "app"})
	s.fixture.api.cfg.PublicURL = ""
	if isError || !strings.Contains(httpsPrompt, `"https://192.168.2.2:7700/api/nodes/n1/services/app/jar?restart=1"`) || !strings.Contains(httpsPrompt, "--cacert") {
		t.Fatalf("HTTPS PublicURL prompt missing https URL or CA hint: %s", httpsPrompt)
	}

	// Revoking the parent jpmcp_ token immediately invalidates its jpupl_ tickets.
	views, _ := s.fixture.api.mcp.list()
	for _, v := range views {
		if v.Name == "发布助手" {
			if _, err := s.fixture.api.mcp.delete(v.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	revokedBody, revokedType := buildMultipart("after-revoke", []byte("PK"))
	if w := sendBearer(http.MethodPost, "/api/nodes/n1/services/app/jar?restart=1", jarTicket, revokedType, revokedBody); w.Code != http.StatusUnauthorized {
		t.Fatalf("jpupl_ ticket still worked after parent token revocation: %d %s", w.Code, w.Body.String())
	}
}

func TestMCPBinaryServiceKindIsolationOnLocalAndChild(t *testing.T) {
	child := newChildFixture(t)
	child.hub.mu.Lock()
	child.hub.nodes["n1"].info.BinaryServiceInstall = true
	child.hub.nodes["n1"].info.BinaryPackages = true
	child.hub.nodes["n1"].info.ControlFiles = true
	child.hub.mu.Unlock()

	parent, handler, _ := newTestController(t, "parent-admin-password")
	stop := make(chan struct{})
	parent.children.start(stop)
	t.Cleanup(func() { close(stop) })

	localConn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	localConn.writeFn = func(m *proto.Message) error {
		go func() {
			localConn.pendingMu.Lock()
			ch := localConn.pending[m.ID]
			delete(localConn.pending, m.ID)
			localConn.pendingMu.Unlock()
			if ch != nil {
				data := json.RawMessage(`{"result":"ok"}`)
				if m.Action == proto.ActionList {
					data = json.RawMessage(`[{"name":"cache1","state":"running"}]`)
				}
				ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: data}
			}
		}()
		return nil
	}
	t.Cleanup(parent.hub.registerConn(proto.NodeInfo{
		ID: "local1", Name: "local-01", OS: "linux", Arch: "amd64",
		BinaryServiceInstall: true, BinaryPackages: true, ControlFiles: true,
	}, localConn, "10.0.0.11"))

	addChild, _ := json.Marshal(map[string]string{"name": "下级生产", "url": child.srv.URL, "username": "admin", "password": "child-admin-password"})
	w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", addChild)
	if w.Code != http.StatusOK {
		t.Fatalf("add child: %d %s", w.Code, w.Body.String())
	}
	var childView childServerView
	if err := json.Unmarshal(w.Body.Bytes(), &childView); err != nil {
		t.Fatal(err)
	}
	waitChildNodes(t, handler, "admin", "parent-admin-password", 3)
	childNodeID := childView.ID + childNodeSeparator + "n1"

	// Create custom role granting ONLY service.add.cache (no service.add.storage).
	roleBody, _ := json.Marshal(roleDefinition{
		ID:      "cache_only",
		Name:    "仅缓存服务",
		Base:    "viewer",
		Menus:   []string{"machines", "services"},
		Actions: []string{"service.add.cache"},
	})
	if got := basicRequest(t, handler, http.MethodPost, "/api/roles", "admin", "parent-admin-password", roleBody); got.Code != http.StatusOK {
		t.Fatalf("create cache_only role: %d %s", got.Code, got.Body.String())
	}
	userBody, _ := json.Marshal(map[string]string{"username": "cache_user", "role": "cache_only", "password": "cache-password-123"})
	if got := basicRequest(t, handler, http.MethodPost, "/api/users", "admin", "parent-admin-password", userBody); got.Code != http.StatusCreated {
		t.Fatalf("create cache_user: %d %s", got.Code, got.Body.String())
	}
	if got := basicRequest(t, handler, http.MethodPut, "/api/users/cache_user/nodes", "admin", "parent-admin-password", []byte(`{"all_nodes":true}`)); got.Code != http.StatusOK {
		t.Fatalf("grant cache_user all nodes: %d %s", got.Code, got.Body.String())
	}

	s := &mcpTestServer{t: t, h: handler}
	if got := basicRequest(t, handler, http.MethodPut, "/api/mcp", "admin", "parent-admin-password", []byte(`{"enabled":true,"lan_only":true}`)); got.Code != http.StatusOK {
		t.Fatalf("enable mcp: %d %s", got.Code, got.Body.String())
	}
	tokReq, _ := json.Marshal(map[string]any{"name": "缓存助手", "username": "cache_user", "read_only": false})
	tokW := basicRequest(t, handler, http.MethodPost, "/api/mcp/tokens", "admin", "parent-admin-password", tokReq)
	var tokOut struct {
		Token string `json:"token"`
	}
	if tokW.Code != http.StatusCreated || json.Unmarshal(tokW.Body.Bytes(), &tokOut) != nil {
		t.Fatalf("issue cache_user token: %d %s", tokW.Code, tokW.Body.String())
	}
	cacheToken := tokOut.Token
	ticketRe := regexp.MustCompile(`jpupl_[A-Za-z0-9_-]+`)

	// 1. jarpilot_large_upload with kind=minio must be rejected without minting any jpupl_ ticket.
	for _, targetPath := range []string{"/api/nodes/local1/binary-service", "/api/nodes/" + childNodeID + "/binary-service"} {
		msg, isError := s.call(cacheToken, "jarpilot_large_upload", map[string]any{
			"path":   targetPath,
			"fields": map[string]any{"kind": "minio", "name": "store1", "port": "9000", "console_port": "9001"},
		})
		if !isError || strings.Contains(msg, "jpupl_") || !strings.Contains(msg, "无权部署文件服务") {
			t.Fatalf("cache_only minted ticket for minio on %s: isError=%v msg=%q", targetPath, isError, msg)
		}
	}

	// 2. jarpilot_large_upload with kind=redis succeeds for both local and child nodes.
	localPrompt, isError := s.call(cacheToken, "jarpilot_large_upload", map[string]any{
		"path":   "/api/nodes/local1/binary-service",
		"fields": map[string]any{"kind": "redis", "name": "cache1", "port": "6379"},
	})
	if isError {
		t.Fatalf("local redis large upload failed: %s", localPrompt)
	}
	localTicket := ticketRe.FindString(localPrompt)

	childPrompt, isError := s.call(cacheToken, "jarpilot_large_upload", map[string]any{
		"path":   "/api/nodes/" + childNodeID + "/binary-service",
		"fields": map[string]any{"kind": "redis", "name": "cache1", "port": "6379"},
	})
	if isError {
		t.Fatalf("child redis large upload failed: %s", childPrompt)
	}
	childTicket := ticketRe.FindString(childPrompt)

	send := func(target, bearer, contentType string, body io.Reader, extra ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://parent.example"+target, body)
		r.RemoteAddr = "10.1.2.3:50000"
		r.Header.Set("Authorization", "Bearer "+bearer)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		for i := 0; i+1 < len(extra); i += 2 {
			r.Header.Set(extra[i], extra[i+1])
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	makeBinaryMP := func(fields map[string]string, afterFile map[string]string) (*bytes.Buffer, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		fw, _ := mw.CreateFormFile("file", "svc-bin")
		_, _ = fw.Write([]byte("\x7fELFfake-binary"))
		for k, v := range afterFile {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		return &buf, mw.FormDataContentType()
	}

	// 3. Reusing the valid redis jpupl_ ticket to upload kind=minio (or smuggling kind after file) must fail with 403 on BOTH local and child nodes!
	beforeChildActions := len(child.seen())
	for _, tc := range []struct {
		label, path, ticket string
	}{
		{"local", "/api/nodes/local1/binary-service", localTicket},
		{"child", "/api/nodes/" + childNodeID + "/binary-service", childTicket},
	} {
		// Direct multipart with kind=minio before file -> 403
		mp, ct := makeBinaryMP(map[string]string{"name": "s1", "kind": "minio", "port": "9000", "console_port": "9001"}, nil)
		if got := send(tc.path, tc.ticket, ct, mp); got.Code != http.StatusForbidden {
			t.Fatalf("%s direct multipart kind=minio: %d %s", tc.label, got.Code, got.Body.String())
		}
		// Smuggling kind=minio AFTER file part -> 403
		mpSmuggle, ctSmuggle := makeBinaryMP(map[string]string{"name": "s1", "port": "9000", "console_port": "9001"}, map[string]string{"kind": "minio"})
		if got := send(tc.path, tc.ticket, ctSmuggle, mpSmuggle); got.Code != http.StatusForbidden {
			t.Fatalf("%s smuggled kind=minio after file: %d %s", tc.label, got.Code, got.Body.String())
		}
		// Staged upload init with kind=minio -> 403
		stagedMinio := `{"size":16,"filename":"minio","fields":{"name":"s1","kind":"minio","port":"9000","console_port":"9001"}}`
		if got := send(tc.path+"?upload_stage=init", tc.ticket, "application/json", strings.NewReader(stagedMinio)); got.Code != http.StatusForbidden {
			t.Fatalf("%s staged init kind=minio: %d %s", tc.label, got.Code, got.Body.String())
		}
	}
	for _, act := range child.seen()[beforeChildActions:] {
		if strings.Contains(act, proto.ActionBinaryServiceInstall) {
			t.Fatalf("forbidden minio install reached child agent: %v", child.seen()[beforeChildActions:])
		}
	}

	// Allowed kind=redis succeeds via both direct multipart and staged upload on child node.
	mpRedis, ctRedis := makeBinaryMP(map[string]string{"name": "cache1", "kind": "redis", "port": "6379"}, nil)
	if got := send("/api/nodes/"+childNodeID+"/binary-service", childTicket, ctRedis, mpRedis); got.Code != http.StatusOK {
		t.Fatalf("child direct multipart kind=redis failed: %d %s", got.Code, got.Body.String())
	}
	payload := []byte("\x7fELFredis-server")
	initRedis := fmt.Sprintf(`{"size":%d,"filename":"redis-server","fields":{"name":"cache2","kind":"redis","port":"6380"}}`, len(payload))
	initRec := send("/api/nodes/"+childNodeID+"/binary-service?upload_stage=init", childTicket, "application/json", strings.NewReader(initRedis))
	var initOut struct {
		UploadID string `json:"upload_id"`
	}
	if initRec.Code != http.StatusCreated || json.Unmarshal(initRec.Body.Bytes(), &initOut) != nil {
		t.Fatalf("child staged init kind=redis: %d %s", initRec.Code, initRec.Body.String())
	}
	if chunkRec := send("/api/nodes/"+childNodeID+"/binary-service?upload_stage=chunk", childTicket, "application/octet-stream", bytes.NewReader(payload),
		"X-JarPilot-Upload-ID", initOut.UploadID, "X-JarPilot-Chunk-Index", "0"); chunkRec.Code != http.StatusOK {
		t.Fatalf("child staged chunk kind=redis: %d %s", chunkRec.Code, chunkRec.Body.String())
	}
	if commitRec := send("/api/nodes/"+childNodeID+"/binary-service", childTicket, "application/json", strings.NewReader("{}"),
		"X-JarPilot-Staged-Upload", initOut.UploadID); commitRec.Code != http.StatusOK {
		t.Fatalf("child staged commit kind=redis: %d %s", commitRec.Code, commitRec.Body.String())
	}
}

func TestMCPUploadTicketRateLimitAndScopeIsolation(t *testing.T) {
	s := newMCPTestServer(t)
	s.fixture.hub.mu.Lock()
	s.fixture.hub.nodes["n1"].info.SafeDeploy = true
	s.fixture.hub.nodes["n1"].info.ControlFiles = true
	origWrite := s.fixture.hub.nodes["n1"].conn.writeFn
	conn := s.fixture.hub.nodes["n1"].conn
	s.fixture.hub.mu.Unlock()
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionList {
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[m.ID]
				delete(conn.pending, m.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(`[{"name":"app","state":"running"}]`)}
				}
			}()
			return nil
		}
		return origWrite(m)
	}

	token := s.token("限流测试", "admin", false)
	prompt, isError := s.call(token, "jarpilot_large_upload", map[string]any{"machine": "n1", "service": "app"})
	if isError {
		t.Fatal(prompt)
	}
	jarTicket := regexp.MustCompile(`jpupl_[A-Za-z0-9_-]+`).FindString(prompt)

	doFrom := func(remote, method, path, tok, contentType string, body io.Reader) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://ctl.example"+path, body)
		r.RemoteAddr = remote
		r.Header.Set("Authorization", "Bearer "+tok)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}

	// 1. 8 forged jpupl_ attempts trigger 401 and lock out the 9th attempt with 429 Too Many Requests.
	for i := 0; i < authFailureLimit; i++ {
		w := doFrom("10.9.0.1:4000", http.MethodPost, "/api/nodes/n1/services/app/jar", fmt.Sprintf("jpupl_forged_%d", i), "", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401", i+1, w.Code)
		}
	}
	if w := doFrom("10.9.0.1:4000", http.MethodPost, "/api/nodes/n1/services/app/jar", jarTicket, "", nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("9th attempt after 8 forged tickets: got %d, want 429", w.Code)
	}

	// 2. Valid jpupl_ hitting wrong paths (> authFailureLimit times) returns 403 without tripping the brute-force limiter.
	for i := 0; i < authFailureLimit+4; i++ {
		w := doFrom("10.9.0.2:4000", http.MethodGet, "/api/nodes", jarTicket, "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("wrong-path attempt %d: got %d, want 403", i+1, w.Code)
		}
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "app.jar")
	_, _ = fw.Write([]byte("PK\x03\x04ok"))
	_ = mw.Close()
	if w := doFrom("10.9.0.2:4000", http.MethodPost, "/api/nodes/n1/services/app/jar", jarTicket, mw.FormDataContentType(), &buf); w.Code != http.StatusOK {
		t.Fatalf("valid upload after >8 scope-refused calls failed: %d %s", w.Code, w.Body.String())
	}
}

func TestMCPUploadTicketDynamicLifecycleAndSamePathGet(t *testing.T) {
	s := newMCPTestServer(t)
	s.fixture.hub.mu.Lock()
	s.fixture.hub.nodes["n1"].info.SafeDeploy = true
	s.fixture.hub.nodes["n1"].info.ControlFiles = true
	origWrite := s.fixture.hub.nodes["n1"].conn.writeFn
	conn := s.fixture.hub.nodes["n1"].conn
	s.fixture.hub.mu.Unlock()
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionList {
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[m.ID]
				delete(conn.pending, m.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(`[{"name":"app","state":"running"}]`)}
				}
			}()
			return nil
		}
		return origWrite(m)
	}

	// P2-2: Ticket expiration is capped by parent token's ExpiresAt when shorter than 30m.
	now := time.Now().UTC().Truncate(time.Second)
	_, shortView, err := s.fixture.api.mcp.create("短效父令牌", "admin", "admin", false, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	shortExp := now.Add(90 * time.Second)
	s.fixture.api.mcp.mu.Lock()
	for i := range s.fixture.api.mcp.file.Tokens {
		if s.fixture.api.mcp.file.Tokens[i].ID == shortView.ID {
			s.fixture.api.mcp.file.Tokens[i].ExpiresAt = &shortExp
		}
	}
	s.fixture.api.mcp.mu.Unlock()
	_, ticketExp, err := s.fixture.api.mcp.issueUploadTicket(shortView.ID, "/api/nodes/n1/jdks", now)
	if err != nil || !ticketExp.Equal(shortExp) {
		t.Fatalf("ticket expiration = %v (err=%v), want capped at parent %v", ticketExp, err, shortExp)
	}

	// P2-1: 64 KiB container request field allowed, IPv6 host brackets preserved, URI brackets escaped for curl globbing.
	adminToken := s.token("管理助手", "admin", false)
	s.fixture.api.cfg.PublicURL = "http://[::1]:7700"
	largeReqJSON := `{"name":"c1","padding":"` + strings.Repeat("x", 10000) + `"}`
	containerPrompt, isError := s.call(adminToken, "jarpilot_large_upload", map[string]any{
		"path":   "/api/nodes/n1/containers?tag=[v1]",
		"fields": map[string]any{"request": largeReqJSON},
	})
	s.fixture.api.cfg.PublicURL = ""
	if isError || !strings.Contains(containerPrompt, `"http://[::1]:7700/api/nodes/n1/containers?tag=%5Bv1%5D"`) {
		t.Fatalf("IPv6 host or curl globbing escape failed: isError=%v prompt=%q", isError, containerPrompt)
	}

	// Same-path GET interception: /api/nodes/n1/jdks supports both GET and POST(upload), but jpupl_ only permits POST.
	jdkPrompt, isError := s.call(adminToken, "jarpilot_large_upload", map[string]any{"path": "/api/nodes/n1/jdks"})
	if isError {
		t.Fatal(jdkPrompt)
	}
	jdkTicket := regexp.MustCompile(`jpupl_[A-Za-z0-9_-]+`).FindString(jdkPrompt)
	getReq := httptest.NewRequest(http.MethodGet, "http://ctl.example/api/nodes/n1/jdks", nil)
	getReq.RemoteAddr = "10.1.2.3:50000"
	getReq.Header.Set("Authorization", "Bearer "+jdkTicket)
	getW := httptest.NewRecorder()
	s.h.ServeHTTP(getW, getReq)
	if getW.Code != http.StatusForbidden {
		t.Fatalf("GET on upload path with jpupl_ ticket: got %d, want 403 (%s)", getW.Code, getW.Body.String())
	}

	// Create operator account, grant n1, mint jpupl_, and exercise dynamic state changes.
	createOps, _ := json.Marshal(map[string]string{"username": "ops_dyn", "role": "operator", "password": "ops-dyn-password-123"})
	if w := basicRequest(t, s.h, http.MethodPost, "/api/users", "admin", mcpTestAdmin, createOps); w.Code != http.StatusCreated {
		t.Fatalf("create ops_dyn: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, s.h, http.MethodPut, "/api/users/ops_dyn/nodes", "admin", mcpTestAdmin, []byte(`{"all_nodes":false,"node_ids":["n1"]}`)); w.Code != http.StatusOK {
		t.Fatalf("grant ops_dyn n1: %d %s", w.Code, w.Body.String())
	}
	opsToken := s.token("动态运维", "ops_dyn", false)
	opsPrompt, isError := s.call(opsToken, "jarpilot_large_upload", map[string]any{"machine": "n1", "service": "app"})
	if isError {
		t.Fatal(opsPrompt)
	}
	opsTicket := regexp.MustCompile(`jpupl_[A-Za-z0-9_-]+`).FindString(opsPrompt)

	uploadJar := func(remote string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", "app.jar")
		_, _ = fw.Write([]byte("PK\x03\x04jar"))
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "http://ctl.example/api/nodes/n1/services/app/jar", &buf)
		r.RemoteAddr = remote
		r.Header.Set("Authorization", "Bearer "+opsTicket)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}

	// Non-LAN client rejected when LANOnly=true.
	if w := uploadJar("203.0.113.55:9000"); w.Code != http.StatusForbidden {
		t.Fatalf("non-LAN jpupl_ upload: got %d, want 403", w.Code)
	}
	// Turning MCP off rejects existing jpupl_ immediately.
	s.settings(false, true)
	if w := uploadJar("10.1.2.3:9000"); w.Code != http.StatusForbidden {
		t.Fatalf("MCP disabled jpupl_ upload: got %d, want 403", w.Code)
	}
	s.settings(true, true)
	if w := uploadJar("10.1.2.3:9000"); w.Code != http.StatusOK {
		t.Fatalf("re-enabled MCP jpupl_ upload: got %d %s", w.Code, w.Body.String())
	}
	// Revoking node n1 visibility from ops_dyn rejects with 404.
	if w := basicRequest(t, s.h, http.MethodPut, "/api/users/ops_dyn/nodes", "admin", mcpTestAdmin, []byte(`{"all_nodes":false,"node_ids":[]}`)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if w := uploadJar("10.1.2.3:9000"); w.Code != http.StatusNotFound {
		t.Fatalf("revoked node access jpupl_ upload: got %d, want 404", w.Code)
	}
	// Restore node access, then downgrade ops_dyn role to viewer -> 403.
	if w := basicRequest(t, s.h, http.MethodPut, "/api/users/ops_dyn/nodes", "admin", mcpTestAdmin, []byte(`{"all_nodes":false,"node_ids":["n1"]}`)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if w := basicRequest(t, s.h, http.MethodPost, "/api/users/ops_dyn/role", "admin", mcpTestAdmin, []byte(`{"role":"viewer"}`)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if w := uploadJar("10.1.2.3:9000"); w.Code != http.StatusForbidden {
		t.Fatalf("downgraded viewer jpupl_ upload: got %d, want 403", w.Code)
	}
}

func TestMCPTokenRenameAndReset(t *testing.T) {
	s := newMCPTestServer(t)
	s.fixture.hub.mu.Lock()
	s.fixture.hub.nodes["n1"].info.SafeDeploy = true
	s.fixture.hub.nodes["n1"].info.ControlFiles = true
	origWrite := s.fixture.hub.nodes["n1"].conn.writeFn
	conn := s.fixture.hub.nodes["n1"].conn
	s.fixture.hub.mu.Unlock()
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionList {
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[m.ID]
				delete(conn.pending, m.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(`[{"name":"app","state":"running"}]`)}
				}
			}()
			return nil
		}
		return origWrite(m)
	}

	// Create a non-admin manager account to verify 403 enforcement.
	createMgr, _ := json.Marshal(map[string]string{"username": "mgr1", "role": "manager", "password": "mgr1-password-123"})
	if w := basicRequest(t, s.h, http.MethodPost, "/api/users", "admin", mcpTestAdmin, createMgr); w.Code != http.StatusCreated {
		t.Fatalf("create mgr1: %d %s", w.Code, w.Body.String())
	}

	// Create a token with expiration and use it once so LastUsedAt / LastIP are populated.
	createTok, _ := json.Marshal(map[string]any{"name": "初始令牌", "username": "admin", "read_only": false, "expires_days": 30})
	createW := basicRequest(t, s.h, http.MethodPost, "/api/mcp/tokens", "admin", mcpTestAdmin, createTok)
	var created struct {
		Token string       `json:"token"`
		Item  mcpTokenView `json:"item"`
	}
	if createW.Code != http.StatusCreated || json.Unmarshal(createW.Body.Bytes(), &created) != nil {
		t.Fatalf("create token: %d %s", createW.Code, createW.Body.String())
	}
	oldToken := created.Token
	tokID := created.Item.ID

	// Use the token to record LastUsedAt/LastIP and mint a jpupl_ upload ticket.
	prompt, isError := s.call(oldToken, "jarpilot_large_upload", map[string]any{"machine": "n1", "service": "app"})
	if isError {
		t.Fatalf("jarpilot_large_upload: %s", prompt)
	}
	ticket := regexp.MustCompile(`jpupl_[A-Za-z0-9_-]+`).FindString(prompt)
	if ticket == "" {
		t.Fatalf("missing jpupl_ ticket in prompt: %s", prompt)
	}

	uploadWithTicket := func(tk string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", "app.jar")
		_, _ = fw.Write([]byte("PK\x03\x04jar"))
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "http://ctl.example/api/nodes/n1/services/app/jar", &buf)
		r.RemoteAddr = "10.1.2.3:50000"
		r.Header.Set("Authorization", "Bearer "+tk)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}

	// Capture an in-flight principal before renaming.
	authReq := httptest.NewRequest(http.MethodPost, "http://ctl.example/mcp", nil)
	authReq.RemoteAddr = "10.1.2.3:50000"
	authReq.Header.Set("Authorization", "Bearer "+oldToken)
	preRenamePrincipal, err := s.fixture.api.mcpPrincipal(authReq)
	if err != nil || preRenamePrincipal.MCPName != "初始令牌" || preRenamePrincipal.MCPHash == "" {
		t.Fatalf("pre-rename principal = %+v, err = %v", preRenamePrincipal, err)
	}

	// 1. Permission & validation guards for PUT /api/mcp/tokens/{id} and POST /api/mcp/tokens/{id}/reset.
	if w := basicRequest(t, s.h, http.MethodPut, "/api/mcp/tokens/"+tokID, "mgr1", "mgr1-password-123", []byte(`{"name":"x"}`)); w.Code != http.StatusForbidden {
		t.Fatalf("manager rename: got %d, want 403", w.Code)
	}
	if w := basicRequest(t, s.h, http.MethodPost, "/api/mcp/tokens/"+tokID+"/reset", "mgr1", "mgr1-password-123", nil); w.Code != http.StatusForbidden {
		t.Fatalf("manager reset: got %d, want 403", w.Code)
	}
	// MCP token itself cannot call rename or reset (REST or via jarpilot_api).
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, "/api/mcp/tokens/" + tokID},
		{http.MethodPost, "/api/mcp/tokens/" + tokID + "/reset"},
	} {
		r := httptest.NewRequest(tc.method, "http://ctl.example"+tc.path, strings.NewReader(`{"name":"self"}`))
		r.RemoteAddr = "10.1.2.3:50000"
		r.Header.Set("Authorization", "Bearer "+oldToken)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("MCP token self-call %s %s: got %d, want 403", tc.method, tc.path, w.Code)
		}
		if text, isErr := s.call(oldToken, "jarpilot_api", map[string]any{"method": tc.method, "path": tc.path, "body": map[string]any{"name": "self"}}); !isErr || !strings.Contains(text, "不能管理 MCP") {
			t.Fatalf("jarpilot_api self-call %s %s: isErr=%v text=%q", tc.method, tc.path, isErr, text)
		}
	}

	// Invalid names, unknown fields, unknown IDs, and malformed multi-segment paths.
	for _, badBody := range []string{
		`{}`,
		`{"name":"   "}`,
		`{"name":"` + strings.Repeat("字", 41) + `"}`,
		`{"name":"bad\nname"}`,
		`{"name":"bad\u007fname"}`,
		`{"name":"ok","extra":1}`,
	} {
		if w := basicRequest(t, s.h, http.MethodPut, "/api/mcp/tokens/"+tokID, "admin", mcpTestAdmin, []byte(badBody)); w.Code != http.StatusBadRequest {
			t.Fatalf("PUT bad body %s: got %d, want 400 (%s)", badBody, w.Code, w.Body.String())
		}
	}
	if w := basicRequest(t, s.h, http.MethodPut, "/api/mcp/tokens/nonexistent", "admin", mcpTestAdmin, []byte(`{"name":"ok"}`)); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "令牌不存在") {
		t.Fatalf("PUT unknown id: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, s.h, http.MethodPost, "/api/mcp/tokens/nonexistent/reset", "admin", mcpTestAdmin, nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "令牌不存在") {
		t.Fatalf("POST reset unknown id: %d %s", w.Code, w.Body.String())
	}
	for _, badPath := range []string{"/api/mcp/tokens/a/b", "/api/mcp/tokens/" + tokID + "/extra"} {
		if w := basicRequest(t, s.h, http.MethodPut, badPath, "admin", mcpTestAdmin, []byte(`{"name":"ok"}`)); w.Code != http.StatusNotFound {
			t.Fatalf("PUT multi-segment path %s: got %d, want 404", badPath, w.Code)
		}
	}
	for _, badPath := range []string{"/api/mcp/tokens/reset", "/api/mcp/tokens/a/b/reset"} {
		if w := basicRequest(t, s.h, http.MethodPost, badPath, "admin", mcpTestAdmin, nil); w.Code != http.StatusNotFound {
			t.Fatalf("POST multi-segment reset %s: got %d, want 404", badPath, w.Code)
		}
	}

	// 2. Rename succeeds, preserves secret / LastUsedAt / jpupl_ ticket, updates in-flight MCPName and audit via.
	renameW := basicRequest(t, s.h, http.MethodPut, "/api/mcp/tokens/"+tokID, "admin", mcpTestAdmin, []byte(`{"name":"  改名后助手  "}`))
	var renamed struct {
		Item mcpTokenView `json:"item"`
	}
	if renameW.Code != http.StatusOK || json.Unmarshal(renameW.Body.Bytes(), &renamed) != nil {
		t.Fatalf("rename: %d %s", renameW.Code, renameW.Body.String())
	}
	if renamed.Item.Name != "改名后助手" || renamed.Item.ID != tokID || renamed.Item.Hint != created.Item.Hint || renamed.Item.LastUsedAt == nil || renamed.Item.ExpiresAt == nil {
		t.Fatalf("renamed item unexpected: %+v", renamed.Item)
	}
	refreshedAfterRename, err := s.fixture.api.refreshMCPPrincipal(preRenamePrincipal)
	if err != nil || refreshedAfterRename.MCPName != "改名后助手" || refreshedAfterRename.MCPHash != preRenamePrincipal.MCPHash {
		t.Fatalf("refreshMCPPrincipal after rename = %+v, err = %v", refreshedAfterRename, err)
	}
	if w := uploadWithTicket(ticket); w.Code != http.StatusOK {
		t.Fatalf("jpupl_ ticket after rename: got %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if text, isErr := s.call(oldToken, "jarpilot_api", map[string]any{"method": "POST", "path": "/api/nodes/n1/services/app/restart"}); isErr || !strings.HasPrefix(text, "HTTP 200") {
		t.Fatalf("old token after rename failed: %q", text)
	}
	auditRenameBytes := basicRequest(t, s.h, http.MethodGet, "/api/audit?n=10", "admin", mcpTestAdmin, nil).Body.Bytes()
	var auditAfterRename struct {
		Entries []struct {
			Via    string `json:"via"`
			Result string `json:"result"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(auditRenameBytes, &auditAfterRename); err != nil {
		t.Fatalf("unmarshal audit: %v", err)
	}
	foundNewVia, foundRenameResult := false, false
	for _, entry := range auditAfterRename.Entries {
		if entry.Via == "MCP · 改名后助手" {
			foundNewVia = true
		}
		if entry.Result == "初始令牌 -> 改名后助手（账号 admin）" {
			foundRenameResult = true
		}
	}
	if !foundNewVia || !foundRenameResult {
		t.Fatalf("audit after rename missing updated via (%v) or summary (%v): %s", foundNewVia, foundRenameResult, string(auditRenameBytes))
	}

	// 3. Reset secret (empty body first, then with optional name): rotates secret, clears LastUsedAt, invalidates old secret, old jpupl_, and in-flight principal.
	resetW := basicRequest(t, s.h, http.MethodPost, "/api/mcp/tokens/"+tokID+"/reset", "admin", mcpTestAdmin, nil)
	var resetOut struct {
		Token string       `json:"token"`
		Item  mcpTokenView `json:"item"`
	}
	if resetW.Code != http.StatusOK || json.Unmarshal(resetW.Body.Bytes(), &resetOut) != nil {
		t.Fatalf("reset empty body: %d %s", resetW.Code, resetW.Body.String())
	}
	newToken := resetOut.Token
	if !strings.HasPrefix(newToken, mcpTokenPrefix) || newToken == oldToken || resetOut.Item.Hint != newToken[len(newToken)-4:] {
		t.Fatalf("reset token invalid: token=%q old=%q item=%+v", newToken, oldToken, resetOut.Item)
	}
	if resetOut.Item.ID != tokID || resetOut.Item.Name != "改名后助手" || resetOut.Item.Username != "admin" || resetOut.Item.ReadOnly != false ||
		resetOut.Item.LastUsedAt != nil || resetOut.Item.LastIP != "" || resetOut.Item.ExpiresAt == nil || !resetOut.Item.ExpiresAt.Equal(*created.Item.ExpiresAt) {
		t.Fatalf("reset metadata mismatch: got %+v, created %+v", resetOut.Item, created.Item)
	}

	// Old secret, old jpupl_ upload ticket, and in-flight principal holding old MCPHash must fail immediately.
	if w := s.post(oldToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("old token after reset: got %d, want 401 (%s)", w.Code, w.Body.String())
	}
	if w := uploadWithTicket(ticket); w.Code != http.StatusUnauthorized {
		t.Fatalf("old jpupl_ ticket after reset: got %d, want 401 (%s)", w.Code, w.Body.String())
	}
	if _, err := s.fixture.api.refreshMCPPrincipal(refreshedAfterRename); err == nil {
		t.Fatal("refreshMCPPrincipal with old MCPHash succeeded after secret reset")
	}

	// New secret works immediately and preserves account / expiry.
	if w := s.post(newToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusOK {
		t.Fatalf("new token ping: %d %s", w.Code, w.Body.String())
	}

	// Reset with simultaneous rename in JSON body.
	resetRenameW := basicRequest(t, s.h, http.MethodPost, "/api/mcp/tokens/"+tokID+"/reset", "admin", mcpTestAdmin, []byte(`{"name":"轮换后新名"}`))
	var resetRenameOut struct {
		Token string       `json:"token"`
		Item  mcpTokenView `json:"item"`
	}
	if resetRenameW.Code != http.StatusOK || json.Unmarshal(resetRenameW.Body.Bytes(), &resetRenameOut) != nil {
		t.Fatalf("reset with name: %d %s", resetRenameW.Code, resetRenameW.Body.String())
	}
	if resetRenameOut.Token == newToken || resetRenameOut.Item.Name != "轮换后新名" || resetRenameOut.Item.LastUsedAt != nil {
		t.Fatalf("reset with name unexpected: %+v", resetRenameOut)
	}
	if w := s.post(newToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("previous rotated token still accepted: %d", w.Code)
	}
	if w := s.post(resetRenameOut.Token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusOK {
		t.Fatalf("second rotated token ping failed: %d %s", w.Code, w.Body.String())
	}

	// Audit log and mcp.json must NEVER contain clear-text new secrets, while recording the new hint summary.
	auditAfterReset := basicRequest(t, s.h, http.MethodGet, "/api/audit?n=20", "admin", mcpTestAdmin, nil).Body.String()
	if strings.Contains(auditAfterReset, newToken) || strings.Contains(auditAfterReset, resetRenameOut.Token) {
		t.Fatal("audit response leaked clear-text rotated token")
	}
	if !strings.Contains(auditAfterReset, "…"+resetOut.Item.Hint) || !strings.Contains(auditAfterReset, "…"+resetRenameOut.Item.Hint) {
		t.Fatalf("audit response missing rotated hint summary: %s", auditAfterReset)
	}
	if rawFile, _ := os.ReadFile(s.fixture.api.mcp.path); strings.Contains(string(rawFile), newToken) || strings.Contains(string(rawFile), resetRenameOut.Token) {
		t.Fatal("mcp.json stored rotated token in clear text")
	}

	// Disk write failure rolls back both rename and reset in memory without breaking the active secret or jpupl_ tickets.
	activeToken := resetRenameOut.Token
	rollPrompt, isErr := s.call(activeToken, "jarpilot_large_upload", map[string]any{"machine": "n1", "service": "app"})
	if isErr {
		t.Fatal(rollPrompt)
	}
	rollTicket := regexp.MustCompile(`jpupl_[A-Za-z0-9_-]+`).FindString(rollPrompt)
	store := s.fixture.api.mcp
	origPath := store.path
	store.mu.Lock()
	store.path = filepath.Join(t.TempDir(), "missing-parent", "subdir", "mcp.json")
	// Make missing-parent a regular file so WriteFile/Mkdir fails deterministically even as root.
	_ = os.WriteFile(filepath.Dir(filepath.Dir(store.path)), []byte("file"), 0o600)
	store.mu.Unlock()
	if w := basicRequest(t, s.h, http.MethodPut, "/api/mcp/tokens/"+tokID, "admin", mcpTestAdmin, []byte(`{"name":"失败改名"}`)); w.Code != http.StatusInternalServerError {
		t.Fatalf("rename on unwritable path: got %d, want 500", w.Code)
	}
	if w := basicRequest(t, s.h, http.MethodPost, "/api/mcp/tokens/"+tokID+"/reset", "admin", mcpTestAdmin, nil); w.Code != http.StatusInternalServerError {
		t.Fatalf("reset on unwritable path: got %d, want 500", w.Code)
	}
	store.mu.Lock()
	store.path = origPath
	store.mu.Unlock()
	if w := s.post(activeToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusOK {
		t.Fatalf("active token broken after failed reset rollback: %d %s", w.Code, w.Body.String())
	}
	if w := uploadWithTicket(rollTicket); w.Code != http.StatusOK {
		t.Fatalf("active jpupl_ ticket broken after failed reset rollback: %d %s", w.Code, w.Body.String())
	}
	views, _ := store.list()
	for _, v := range views {
		if v.ID == tokID && v.Name != "轮换后新名" {
			t.Fatalf("failed rename was not rolled back: got %q", v.Name)
		}
	}

	// 4. Expired token cannot be reset (400).
	store.mu.Lock()
	for i := range store.file.Tokens {
		if store.file.Tokens[i].ID == tokID {
			past := time.Now().Add(-time.Minute)
			store.file.Tokens[i].ExpiresAt = &past
		}
	}
	store.mu.Unlock()
	expResetW := basicRequest(t, s.h, http.MethodPost, "/api/mcp/tokens/"+tokID+"/reset", "admin", mcpTestAdmin, nil)
	if expResetW.Code != http.StatusBadRequest || !strings.Contains(expResetW.Body.String(), "已过期") {
		t.Fatalf("expired token reset: got %d %s, want 400", expResetW.Code, expResetW.Body.String())
	}
}
