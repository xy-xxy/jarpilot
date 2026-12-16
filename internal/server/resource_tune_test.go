package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// tuneAgent is a machine that records what it is asked. While hold is set its
// replies wait, which keeps the operation running.
type tuneAgent struct {
	mu   sync.Mutex
	got  []*proto.Message
	hold chan struct{}
}

func (f *tuneAgent) calls() []*proto.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*proto.Message(nil), f.got...)
}

func (f *tuneAgent) register(t *testing.T, hub *Hub, info proto.NodeInfo) {
	t.Helper()
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		f.mu.Lock()
		f.got = append(f.got, m)
		hold := f.hold
		f.mu.Unlock()
		go func() {
			if hold != nil {
				<-hold
			}
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(`{"active":true,"cpu_percent":12.5}`)}
			}
		}()
		return nil
	}
	t.Cleanup(hub.registerConn(info, conn, "10.0.0.5"))
}

// Everything a role can be given, including the record of other operations.
func saveTuneRoles(t *testing.T, accounts *accountStore) {
	t.Helper()
	for id, base := range map[string]string{"all-viewer": "viewer", "all-manager": "manager"} {
		role := roleDefinition{ID: id, Name: id, Base: base}
		for _, menu := range roleMenuCatalog {
			role.Menus = append(role.Menus, menu.ID)
		}
		for _, action := range roleActionCatalog {
			role.Actions = append(role.Actions, action.ID)
		}
		if err := accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
		if err := accounts.create("u-"+id, id, rolesTestPassword); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess("u-"+id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResourceTuneIsForTheSuperAdministrator(t *testing.T) {
	s := newDialEditServer(t, map[string]string{"manager1": "manager", "operator1": "operator", "developer1": "developer", "viewer1": "viewer"})
	saveTuneRoles(t, s.accounts)
	agent := &tuneAgent{}
	agent.register(t, s.hub, proto.NodeInfo{ID: "n", Name: "app-01", OS: "linux", Arch: "amd64", ResourceTune: true})
	(&tuneAgent{}).register(t, s.hub, proto.NodeInfo{ID: "old", Name: "app-02", OS: "linux", Arch: "amd64"})
	const path = "/api/nodes/n/resource-tune"
	body := `{"cpu":{"enabled":true,"min_percent":30,"max_percent":45},"memory":{"enabled":false,"min_percent":40,"max_percent":50},"disk":{"enabled":true,"path":" /data ","target_percent":60},"duration_minutes":60}`
	post := func(user, path, body string) *httptest.ResponseRecorder {
		return s.request(user, http.MethodPost, path, "application/json", []byte(body))
	}

	others := []string{"manager1", "operator1", "developer1", "viewer1", "u-all-viewer", "u-all-manager"}
	for _, user := range others {
		for _, p := range []string{path, path + "/", "/api/nodes/old/resource-tune"} {
			if w := s.request(user, http.MethodGet, p, "", nil); w.Code != http.StatusForbidden {
				t.Errorf("%s GET %s: %d %s, want 403", user, p, w.Code, w.Body.String())
			}
			if w := post(user, p, body); w.Code != http.StatusForbidden {
				t.Errorf("%s POST %s: %d %s, want 403", user, p, w.Code, w.Body.String())
			}
		}
	}
	if calls := agent.calls(); len(calls) != 0 {
		t.Fatalf("a refused request reached the Agent: %+v", calls)
	}

	if w := s.request("admin", http.MethodGet, path, "", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cpu_percent":12.5`) {
		t.Fatalf("admin GET: %d %s", w.Code, w.Body.String())
	}
	if w := post("admin", path, body); w.Code != http.StatusOK {
		t.Fatalf("admin POST: %d %s", w.Code, w.Body.String())
	}
	calls := agent.calls()
	if len(calls) != 2 || calls[0].Action != proto.ActionResourceTuneGet || calls[1].Action != proto.ActionResourceTuneSet {
		t.Fatalf("Agent calls: %+v", calls)
	}
	var sent proto.ResourceTunePayload
	want := proto.ResourceTunePayload{
		CPU:             proto.ResourceTuneRange{Enabled: true, MinPercent: 30, MaxPercent: 45},
		Disk:            proto.ResourceTuneDisk{Enabled: true, Path: "/data", TargetPercent: 60},
		DurationMinutes: 60,
	}
	if err := json.Unmarshal(calls[1].Payload, &sent); err != nil || sent != want {
		t.Fatalf("sent %+v (%v), want %+v", sent, err, want)
	}

	for name, bad := range map[string]string{
		"not JSON":        `{`,
		"above 85%":       `{"cpu":{"enabled":true,"min_percent":30,"max_percent":86}}`,
		"negative":        `{"memory":{"enabled":true,"min_percent":-1,"max_percent":40}}`,
		"min over max":    `{"memory":{"enabled":true,"min_percent":50,"max_percent":40}}`,
		"disk, no path":   `{"disk":{"enabled":true,"target_percent":60}}`,
		"over 30 days":    `{"cpu":{"enabled":true,"min_percent":30,"max_percent":45},"duration_minutes":43201}`,
		"negative length": `{"duration_minutes":-1}`,
	} {
		if w := post("admin", path, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, w.Code, w.Body.String())
		}
	}
	// An Agent from before the feature, and one that is not connected.
	for _, p := range []string{"/api/nodes/old/resource-tune", "/api/nodes/missing/resource-tune"} {
		for _, w := range []*httptest.ResponseRecorder{s.request("admin", http.MethodGet, p, "", nil), post("admin", p, body)} {
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "请先升级 Agent") {
				t.Errorf("%s: %d %s, want 409", p, w.Code, w.Body.String())
			}
		}
	}
	if calls := agent.calls(); len(calls) != 2 {
		t.Fatalf("a refused setting reached the Agent: %+v", calls[2:])
	}
}

// The running operation and its record show to the super administrator only,
// even to roles that read everything else that happened to the machine.
func TestResourceTuneRecordIsHidden(t *testing.T) {
	s := newDialEditServer(t, map[string]string{"manager1": "manager"})
	saveTuneRoles(t, s.accounts)
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	defer release()
	agent := &tuneAgent{hold: hold}
	agent.register(t, s.hub, proto.NodeInfo{ID: "n", Name: "app-01", OS: "linux", Arch: "amd64", ResourceTune: true})
	for _, user := range []string{"admin", "manager1", "u-all-viewer", "u-all-manager"} {
		s.session(user) // signed in before anything is running
	}
	done := make(chan int)
	go func() {
		done <- s.request("admin", http.MethodPost, "/api/nodes/n/resource-tune", "application/json", []byte(`{"cpu":{"enabled":true,"min_percent":30,"max_percent":45}}`)).Code
	}()
	for deadline := time.Now().Add(10 * time.Second); len(agent.calls()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the setting never reached the Agent")
		}
	}
	read := func(user, path string) string {
		t.Helper()
		w := s.request(user, http.MethodGet, path, "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", user, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	check := func(when string, paths ...string) {
		t.Helper()
		for _, path := range paths {
			if !strings.Contains(read("admin", path), "resource-tune") {
				t.Errorf("%s: %s hides it from the super administrator", when, path)
			}
			for _, user := range []string{"manager1", "u-all-viewer", "u-all-manager"} {
				if body := read(user, path); strings.Contains(body, "resource-tune") {
					t.Errorf("%s: %s shows it to %s: %s", when, path, user, body)
				}
			}
		}
	}
	check("running", "/api/operations")
	release()
	if code := <-done; code != http.StatusOK {
		t.Fatalf("admin POST: %d", code)
	}
	check("finished", "/api/operations", "/api/audit?n=200")
}

func TestResourceTuneThroughChildController(t *testing.T) {
	api := &apiServer{}
	ask := func(method, role, roleID string) (int, error) {
		r := httptest.NewRequest(method, "/api/nodes/c~n/resource-tune", nil)
		r = r.WithContext(context.WithValue(r.Context(), principalContextKey{}, principal{Username: "u", Role: role, RoleID: roleID}))
		return api.childAccessError(r.Context(), r, nil, "c~n", "n", []string{"resource-tune"}, nil)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if code, err := ask(method, "admin", "admin"); code != 0 || err != nil {
			t.Errorf("admin %s: %d %v", method, code, err)
		}
		for _, role := range []string{"manager", "operator", "developer", "viewer"} {
			for _, id := range []string{role, "custom"} {
				if code, err := ask(method, role, id); code != http.StatusForbidden || err == nil {
					t.Errorf("%s (%s) %s: %d %v, want 403", role, id, method, code, err)
				}
			}
		}
	}

	for path, want := range map[string]bool{
		"/api/nodes/n/resource-tune":    true,
		"/api/nodes/n/resource-tune/":   true,
		"/api/nodes/c~n/resource-tune":  true,
		"/api/nodes/resource-tune/jdks": false,
		"/api/nodes/n/jdks":             false,
		"/api/nodes":                    false,
	} {
		if got := isResourceTunePath(path); got != want {
			t.Errorf("isResourceTunePath(%q) = %v", path, got)
		}
	}
	for _, role := range []string{"manager", "viewer"} {
		if api.canViewOperationPath(principal{Username: "u", Role: role}, "/api/nodes/c~n/resource-tune") {
			t.Errorf("%s sees the record of a child controller's machine", role)
		}
	}
}

func TestResourceTuneRefusesMCPTokens(t *testing.T) {
	s := newDialEditServer(t, nil)
	agent := &tuneAgent{}
	agent.register(t, s.hub, proto.NodeInfo{ID: "n", Name: "app-01", OS: "linux", Arch: "amd64", ResourceTune: true})

	if w := s.request("admin", http.MethodPut, "/api/mcp", "application/json", []byte(`{"enabled":true,"lan_only":true}`)); w.Code != http.StatusOK {
		t.Fatalf("enable MCP: %d %s", w.Code, w.Body.String())
	}
	issueToken := func(name string, readOnly bool) string {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"name": name, "username": "admin", "read_only": readOnly})
		w := s.request("admin", http.MethodPost, "/api/mcp/tokens", "application/json", payload)
		var out struct {
			Token string `json:"token"`
		}
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Token == "" {
			t.Fatalf("issue MCP token %s: %d %s", name, w.Code, w.Body.String())
		}
		return out.Token
	}
	rwToken := issueToken("admin-rw", false)
	roToken := issueToken("admin-ro", true)

	bearerReq := func(token, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://parent.example"+path, strings.NewReader(body))
		r.RemoteAddr = "10.1.2.3:50000"
		r.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}

	// Sanity check: the admin writable MCP token is valid and works on normal APIs.
	if w := bearerReq(rwToken, http.MethodGet, "/api/nodes", ""); w.Code != http.StatusOK {
		t.Fatalf("admin MCP token GET /api/nodes: %d %s", w.Code, w.Body.String())
	}

	tuneBody := `{"cpu":{"enabled":true,"min_percent":30,"max_percent":45}}`
	for _, tok := range []string{rwToken, roToken} {
		for _, p := range []string{"/api/nodes/n/resource-tune", "/api/nodes/n/resource-tune/", "/api/nodes/c~n/resource-tune"} {
			if w := bearerReq(tok, http.MethodGet, p, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "不能用 MCP 令牌调用") {
				t.Errorf("GET %s with MCP token: %d %s, want 403", p, w.Code, w.Body.String())
			}
			if w := bearerReq(tok, http.MethodPost, p, tuneBody); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "不能用 MCP 令牌调用") {
				t.Errorf("POST %s with MCP token: %d %s, want 403", p, w.Code, w.Body.String())
			}
		}
	}

	// Also refused through MCP tools/call (jarpilot_api).
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		args := map[string]any{"method": method, "path": "/api/nodes/n/resource-tune"}
		if method == http.MethodPost {
			args["body"] = map[string]any{"cpu": map[string]any{"enabled": true, "min_percent": 30, "max_percent": 45}}
		}
		params, _ := json.Marshal(map[string]any{"name": "jarpilot_api", "arguments": args})
		r := httptest.NewRequest(http.MethodPost, "http://parent.example/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(params)+`}`))
		r.RemoteAddr = "10.1.2.3:50000"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Authorization", "Bearer "+rwToken)
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		reply := decodeMCP(t, w)
		if !reply.Result.IsError || !strings.Contains(string(w.Body.Bytes()), "不能用 MCP 令牌调用") {
			t.Errorf("MCP tools/call %s resource-tune: %d %s", method, w.Code, w.Body.String())
		}
	}

	if calls := agent.calls(); len(calls) != 0 {
		t.Fatalf("an MCP request reached the Agent: %+v", calls)
	}
}
