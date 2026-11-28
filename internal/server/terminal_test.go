package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestTerminalAPIAllowsOnlyManagersWithVisibleSupportedAgent(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", ViewerPassword: "viewer-password-123", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct{ name, role string }{{"manager1", "manager"}, {"operator1", "operator"}, {"developer1", "developer"}} {
		if err := accounts.create(u.name, u.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(u.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	calls := 0
	conn.writeFn = func(msg *proto.Message) error {
		if msg.Action != proto.ActionTerminalExec {
			t.Fatalf("action %s", msg.Action)
		}
		var p proto.TerminalExecPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil || p.Command != "echo ok" || p.TimeoutSeconds != 30 {
			t.Fatalf("payload %+v, %v", p, err)
		}
		calls++
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"output":"ok","exit_code":0,"duration_ms":1}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", TerminalExec: true}, conn: conn}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	request := func(username, password, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/terminal", strings.NewReader(body))
		r.SetBasicAuth(username, password)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, role := range []string{"operator1", "developer1"} {
		if got := request(role, "test-password-123", `{"command":"echo ok"}`); got.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", role, got.Code)
		}
	}
	if got := request("viewer", "viewer-password-123", `{"command":"echo ok"}`); got.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", got.Code)
	}
	if calls != 0 {
		t.Fatal("unauthorized command reached Agent")
	}
	for _, u := range []struct{ username, password string }{{"manager1", "test-password-123"}, {"admin", "initial-admin-password"}} {
		if got := request(u.username, u.password, `{"command":"echo ok"}`); got.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", u.username, got.Code, got.Body.String())
		}
	}
	if calls != 2 {
		t.Fatalf("Agent calls = %d", calls)
	}
	if got := request("admin", "initial-admin-password", `{"command":" "}`); got.Code != http.StatusBadRequest {
		t.Fatalf("empty command: %d", got.Code)
	}
	if got := request("admin", "initial-admin-password", `{"command":"echo ok","timeout_seconds":121}`); got.Code != http.StatusBadRequest {
		t.Fatalf("timeout: %d", got.Code)
	}
	hub.nodes["n"].info.TerminalExec = false
	if got := request("admin", "initial-admin-password", `{"command":"echo ok"}`); got.Code != http.StatusConflict {
		t.Fatalf("old Agent: %d", got.Code)
	}
	hub.nodes["n"].info.TerminalExec = true
	if err := accounts.setNodeAccess("manager1", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := request("manager1", "test-password-123", `{"command":"echo ok"}`); got.Code != http.StatusNotFound {
		t.Fatalf("hidden node terminal: %d", got.Code)
	}
}

// A streamed command belongs to the account that started it.
func TestTerminalStreamAPI(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", ViewerPassword: "viewer-password-123", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Reading is a GET, which must follow the right to run commands, not the
	// preset the role started from.
	for _, role := range []roleDefinition{
		{ID: "custom_exec", Name: "自定义终端", Base: "viewer", Menus: []string{"machines"}, Actions: []string{"machine.terminal"}},
		{ID: "no_exec", Name: "无终端", Base: "manager", Menus: []string{"machines"}, Actions: []string{"machine.group"}},
	} {
		if err := accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []struct{ name, role string }{{"manager1", "manager"}, {"manager2", "manager"}, {"operator1", "operator"}, {"developer1", "developer"}, {"executor", "custom_exec"}, {"noexec", "no_exec"}} {
		if err := accounts.create(u.name, u.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(u.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	const id = "0123456789abcdef0123456789abcdef"
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actionsMu sync.Mutex
	var actions []string
	conn.writeFn = func(msg *proto.Message) error {
		actionsMu.Lock()
		actions = append(actions, msg.Action)
		actionsMu.Unlock()
		data := `{}`
		switch msg.Action {
		case proto.ActionTerminalStart:
			var p proto.TerminalExecPayload
			if err := json.Unmarshal(msg.Payload, &p); err != nil || p.Command != "ping 10.0.0.1" || p.TimeoutSeconds != 600 {
				t.Errorf("start payload %+v, %v", p, err)
			}
			data = `{"id":"` + id + `"}`
		case proto.ActionTerminalRead:
			var p proto.TerminalReadPayload
			if err := json.Unmarshal(msg.Payload, &p); err == nil && p.ID == id && p.Offset == terminalEndOffset {
				// The Server waiting for the end, to record it.
				data = `{"output":"","offset":17,"done":true,"exit_code":2,"duration_ms":30}`
				break
			}
			if err := json.Unmarshal(msg.Payload, &p); err != nil || p.ID != id || p.Offset != 12 || p.WaitMS != 5000 {
				t.Errorf("read payload %+v, %v", p, err)
			}
			data = `{"output":"reply","offset":17,"exit_code":0,"duration_ms":1}`
		case proto.ActionTerminalStop:
			var p proto.TerminalStopPayload
			if err := json.Unmarshal(msg.Payload, &p); err != nil || p.ID != id {
				t.Errorf("stop payload %+v, %v", p, err)
			}
		default:
			t.Errorf("action %s", msg.Action)
		}
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(data)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", TerminalExec: true, TerminalStream: true}, conn: conn}
	hub.nodes["m"] = &nodeEntry{info: proto.NodeInfo{ID: "m", TerminalExec: true, TerminalStream: true}, conn: conn}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	request := func(username, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		password := "test-password-123"
		if username == "viewer" {
			password = "viewer-password-123"
		}
		r.SetBasicAuth(username, password)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const start, output, stop = "/api/nodes/n/terminal/start", "/api/nodes/n/terminal/output/" + id + "?offset=12&wait=5", "/api/nodes/n/terminal/stop/" + id
	command := `{"command":"ping 10.0.0.1"}`
	for _, user := range []string{"viewer", "operator1", "developer1", "noexec"} {
		for _, r := range [][2]string{{http.MethodPost, start}, {http.MethodGet, output}, {http.MethodPost, stop}} {
			if got := request(user, r[0], r[1], command); got.Code != http.StatusForbidden {
				t.Errorf("%s %s: %d %s", user, r[1], got.Code, got.Body)
			}
		}
	}
	if got := request("manager1", http.MethodGet, output, ""); got.Code != http.StatusNotFound {
		t.Errorf("command nobody started: %d", got.Code)
	}
	actionsMu.Lock()
	reached := len(actions)
	actionsMu.Unlock()
	if reached != 0 {
		t.Fatalf("refused requests reached the Agent: %v", reached)
	}
	for _, body := range []string{`{"command":" "}`, `{"command":"x","timeout_seconds":3601}`, `{"command":"x","extra":1}`, `{"command":"x"}{}`} {
		if got := request("manager1", http.MethodPost, start, body); got.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, got.Code)
		}
	}
	for _, user := range []string{"executor", "manager1"} {
		if got := request(user, http.MethodPost, start, command); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), id) {
			t.Fatalf("%s start: %d %s", user, got.Code, got.Body)
		}
		got := request(user, http.MethodGet, output, "")
		if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"reply"`) || got.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s output: %d %s", user, got.Code, got.Body)
		}
	}
	// Now owned by manager1.
	for _, r := range [][2]string{{http.MethodGet, output}, {http.MethodPost, stop}} {
		if got := request("manager2", r[0], r[1], ""); got.Code != http.StatusNotFound {
			t.Errorf("another manager %s: %d", r[1], got.Code)
		}
		if got := request("manager1", r[0], strings.Replace(r[1], "/n/", "/m/", 1), ""); got.Code != http.StatusNotFound {
			t.Errorf("another machine %s: %d", r[1], got.Code)
		}
	}
	for _, query := range []string{"", "?offset=-1&wait=1", "?offset=0&wait=21", "?offset=x&wait=1", "?offset=0&wait=-1"} {
		if got := request("manager1", http.MethodGet, "/api/nodes/n/terminal/output/"+id+query, ""); got.Code != http.StatusBadRequest {
			t.Errorf("query %q: %d", query, got.Code)
		}
	}
	if got := request("manager1", http.MethodPost, stop, ""); got.Code != http.StatusOK {
		t.Errorf("stop: %d %s", got.Code, got.Body)
	}
	if err := accounts.setNodeAccess("manager1", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := request("manager1", http.MethodGet, output, ""); got.Code != http.StatusNotFound || strings.Contains(got.Body.String(), "reply") {
		t.Errorf("machine hidden meanwhile: %d", got.Code)
	}
	hub.nodes["n"].info.TerminalStream = false
	if got := request("executor", http.MethodPost, start, command); got.Code != http.StatusConflict {
		t.Errorf("old Agent: %d", got.Code)
	}
	for _, r := range [][2]string{{http.MethodGet, start}, {http.MethodPost, output}, {http.MethodGet, stop}} {
		if got := request("executor", r[0], r[1], ""); got.Code == http.StatusOK {
			t.Errorf("%s %s accepted", r[0], r[1])
		}
	}
}

func TestTerminalOwnersExpire(t *testing.T) {
	var owners terminalOwners
	owners.add("old", "n", "u", -2*terminalOwnerGrace)
	if owners.owns("old", "n", "u") {
		t.Fatal("expired command still owned")
	}
	owners.add("new", "n", "u", time.Minute)
	if !owners.owns("new", "n", "u") || owners.owns("new", "n", "v") || owners.owns("new", "m", "u") || len(owners.items) != 1 {
		t.Fatalf("owners: %+v", owners.items)
	}
}
