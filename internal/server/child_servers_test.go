package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

type childFixture struct {
	srv     *httptest.Server
	api     *apiServer
	paths   Paths
	hub     *Hub
	mu      sync.Mutex
	actions []string
}

func (f *childFixture) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.actions...)
}

func newTestController(t *testing.T, password string) (*apiServer, http.Handler, Paths) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: password, ListenAddr: "127.0.0.1:0"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(NewHub("token", paths.NodesFile()), cfg, paths, nil, accounts)
	return h.(*handlerWithConsoles).consoles.api, h, paths
}

// newChildFixture runs a child controller with one fake machine "n1".
func newChildFixture(t *testing.T) *childFixture {
	t.Helper()
	api, handler, paths := newTestController(t, "child-admin-password")
	f := &childFixture{api: api, paths: paths, hub: api.hub}
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		f.mu.Lock()
		f.actions = append(f.actions, m.Action+":"+m.Name)
		f.mu.Unlock()
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				data, _ := json.Marshal(map[string]string{"result": "ok", "action": m.Action})
				if m.Action == proto.ActionDBList {
					data = json.RawMessage(`{"conns":[{"name":"main","type":"mysql","host":"127.0.0.1","port":3306,"revision":"r1"},{"name":"cache","type":"redis","host":"127.0.0.1","port":6379,"revision":"r2"}]}`)
				}
				ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: data}
			}
		}()
		return nil
	}
	cleanup := f.hub.registerConn(proto.NodeInfo{ID: "n1", Name: "app-01", OS: "linux", Arch: "amd64", TerminalStream: true}, conn, "10.0.0.5")
	t.Cleanup(cleanup)
	t.Cleanup(f.hub.registerConn(proto.NodeInfo{ID: "n2", Name: "web-02", OS: "linux", Arch: "amd64", FrontendOnly: true}, conn, "10.0.0.6"))
	f.hub.mu.Lock()
	f.hub.nodes["n1"].services = json.RawMessage(`[{"name":"app","state":"running"}]`)
	f.hub.mu.Unlock()
	f.srv = httptest.NewServer(handler)
	t.Cleanup(f.srv.Close)
	return f
}

func basicRequest(t *testing.T, h http.Handler, method, path, user, password string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://parent.example"+path, bytes.NewReader(body))
	r.SetBasicAuth(user, password)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func waitChildNodes(t *testing.T, h http.Handler, user, password string, want int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := basicRequest(t, h, http.MethodGet, "/api/nodes", user, password, nil)
		var nodes []map[string]any
		if w.Code == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &nodes) == nil && len(nodes) == want {
			return nodes
		}
		if time.Now().After(deadline) {
			t.Fatalf("parent nodes never reached %d: %d %s", want, w.Code, w.Body.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestChildControllerListsAndControlsMachines(t *testing.T) {
	child := newChildFixture(t)
	parent, handler, parentPaths := newTestController(t, "parent-admin-password")
	stop := make(chan struct{})
	defer close(stop)
	parent.children.start(stop)

	add, _ := json.Marshal(map[string]string{"name": "生产", "url": child.srv.URL, "username": "admin", "password": "wrong-password"})
	if w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", add); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "登录失败") {
		t.Fatalf("wrong child password accepted: %d %s", w.Code, w.Body.String())
	}
	add, _ = json.Marshal(map[string]string{"name": "生产", "url": child.srv.URL, "username": "admin", "password": "child-admin-password"})
	w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", add)
	if w.Code != http.StatusOK {
		t.Fatalf("add child: %d %s", w.Code, w.Body.String())
	}
	var view childServerView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || !childIDRe.MatchString(view.ID) || view.KeyFingerprint == "" {
		t.Fatalf("child view = %#v (%v)", view, err)
	}
	if strings.Contains(w.Body.String(), "child-admin-password") {
		t.Fatal("password leaked in child view")
	}
	stored, err := os.ReadFile(filepath.Join(parentPaths.Base, "children.json"))
	if err != nil || !strings.Contains(string(stored), view.KeyFingerprint) {
		t.Fatalf("children.json missing pinned key: %v", err)
	}

	nodes := waitChildNodes(t, handler, "admin", "parent-admin-password", 2)
	fullID := view.ID + childNodeSeparator + "n1"
	if nodes[0]["id"] != fullID || nodes[0]["name"] != "app-01" || nodes[0]["group_id"] != "" {
		t.Fatalf("child node = %#v", nodes[0])
	}
	info, _ := nodes[0]["child"].(map[string]any)
	if info["name"] != "生产" || info["server_online"] != true {
		t.Fatalf("child info = %#v", info)
	}

	// Control a child machine through the parent.
	w = basicRequest(t, handler, http.MethodPost, "/api/nodes/"+fullID+"/services/app/stop", "admin", "parent-admin-password", []byte(`{}`))
	if w.Code != http.StatusOK {
		t.Fatalf("stop through parent: %d %s", w.Code, w.Body.String())
	}
	found := false
	for _, action := range child.seen() {
		if action == proto.ActionStop+":app" {
			found = true
		}
	}
	if !found {
		t.Fatalf("child agent did not receive stop: %v", child.seen())
	}

	// Parent roles still apply: a viewer here cannot act on a child machine,
	// and an operator cannot read a terminal it did not start.
	if err := parent.accounts.create("viewer1", "viewer", "viewer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := parent.accounts.create("ops1", "operator", "operator-password-123"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"viewer1", "ops1"} {
		if err := parent.accounts.setNodeAccess(name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	if w := basicRequest(t, handler, http.MethodPost, "/api/nodes/"+fullID+"/services/app/stop", "viewer1", "viewer-password-123", []byte(`{}`)); w.Code != http.StatusForbidden {
		t.Fatalf("viewer stopped a child service: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+fullID+"/terminal/output/abc", "ops1", "operator-password-123", nil); w.Code != http.StatusForbidden {
		t.Fatalf("operator read a child terminal: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+fullID+"/terminal/output/abc", "admin", "parent-admin-password", nil); w.Code != http.StatusNotFound {
		t.Fatalf("terminal of another account readable: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, handler, http.MethodPost, "/api/nodes/"+fullID+"/group", "admin", "parent-admin-password", []byte(`{"group_id":""}`)); w.Code != http.StatusConflict {
		t.Fatalf("parent group applied to child machine: %d %s", w.Code, w.Body.String())
	}

	// Developers run SQL only on SQL connections, naming the checked revision.
	if err := parent.accounts.create("dev1", "developer", "developer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := parent.accounts.setNodeAccess("dev1", true, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/db/main/query", `{"query":"select 1"}`, http.StatusForbidden},
		{"/db/main/query", `{"query":"select 1","expected":"old"}`, http.StatusForbidden},
		{"/db/cache/query", `{"query":"keys *","expected":"r2"}`, http.StatusForbidden},
		{"/db/main/query", `{"query":"select 1","expected":"r1"}`, http.StatusOK},
		{"/db/main/ping", `{}`, http.StatusForbidden},
		{"/db", `{"name":"bad-sqlite","type":"sqlite","db_name":"/tmp/a.db","create_only":true}`, http.StatusForbidden},
		{"/db/main/rename", `{"name":"to-sqlite","type":"sqlite","db_name":"/tmp/a.db","revision":"r1"}`, http.StatusForbidden},
	} {
		if w := basicRequest(t, handler, http.MethodPost, "/api/nodes/"+fullID+tc.path, "dev1", "developer-password-123", []byte(tc.body)); w.Code != tc.want {
			t.Fatalf("developer %s %s = %d %s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}

	// Unknown endpoints are not forwarded.
	before := len(child.seen())
	if w := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+fullID+"/not-an-endpoint", "admin", "parent-admin-password", nil); w.Code != http.StatusNotFound || len(child.seen()) != before {
		t.Fatalf("unknown endpoint forwarded: %d", w.Code)
	}

	// Machine visibility on the parent covers child machines too, including
	// the second machine named by a remote frontend link.
	if err := parent.accounts.setNodeAccess("ops1", false, []string{fullID}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"target_node":"` + view.ID + `~n2","path":"/srv/www"}`,
		`{"TARGET_NODE":"` + view.ID + `~n2","path":"/srv/www"}`,
	} {
		if w := basicRequest(t, handler, http.MethodPost, "/api/nodes/"+fullID+"/services/app/remote-web", "ops1", "operator-password-123", []byte(body)); w.Code != http.StatusNotFound {
			t.Fatalf("remote web link to a hidden machine: %s => %d %s", body, w.Code, w.Body.String())
		}
	}
	if w := basicRequest(t, handler, http.MethodPost, "/api/nodes/"+fullID+"/services/app/remote-web", "ops1", "operator-password-123", []byte(`{"target_node":"n2","path":"/srv/www"}`)); w.Code != http.StatusBadRequest {
		t.Fatalf("untranslated remote web target accepted: %d %s", w.Code, w.Body.String())
	}
	if err := parent.accounts.setNodeAccess("ops1", false, []string{"other"}); err != nil {
		t.Fatal(err)
	}
	if nodes := waitChildNodes(t, handler, "ops1", "operator-password-123", 0); len(nodes) != 0 {
		t.Fatalf("hidden child machine listed: %v", nodes)
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+fullID+"/services", "ops1", "operator-password-123", nil); w.Code != http.StatusNotFound {
		t.Fatalf("hidden child machine reachable: %d", w.Code)
	}

	// A changed child key is refused until re-trusted.
	state := parent.children.get(view.ID)
	parent.children.mu.Lock()
	state.cfg.KeyFingerprint = strings.Repeat("0", 64)
	parent.children.mu.Unlock()
	replacement, err := parent.children.newState(state.cfg)
	if err != nil {
		t.Fatal(err)
	}
	parent.children.mu.Lock()
	state.cancel()
	parent.children.items[view.ID] = replacement
	parent.children.mu.Unlock()
	if w := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+fullID+"/services", "admin", "parent-admin-password", nil); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "公钥") {
		t.Fatalf("changed key accepted: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, handler, http.MethodPost, "/api/children/retrust", "admin", "parent-admin-password", []byte(`{"id":"`+view.ID+`"}`)); w.Code != http.StatusOK {
		t.Fatalf("retrust: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+fullID+"/services", "admin", "parent-admin-password", nil); w.Code == http.StatusBadGateway {
		t.Fatalf("retrusted child still refused: %s", w.Body.String())
	}

	// Only a super admin changes the list; a manager may read it.
	if err := parent.accounts.create("mgr1", "manager", "manager-password-123"); err != nil {
		t.Fatal(err)
	}
	if w := basicRequest(t, handler, http.MethodPost, "/api/children/remove", "mgr1", "manager-password-123", []byte(`{"id":"`+view.ID+`"}`)); w.Code != http.StatusForbidden {
		t.Fatalf("manager removed a child: %d", w.Code)
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/children", "mgr1", "manager-password-123", nil); w.Code != http.StatusForbidden {
		t.Fatalf("manager with a machine list read children: %d %s", w.Code, w.Body.String())
	}
	if err := parent.accounts.setNodeAccess("mgr1", true, nil); err != nil {
		t.Fatal(err)
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/children", "mgr1", "manager-password-123", nil); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "password") {
		t.Fatalf("manager list: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, handler, http.MethodPost, "/api/children/remove", "admin", "parent-admin-password", []byte(`{"id":"`+view.ID+`"}`)); w.Code != http.StatusOK {
		t.Fatalf("remove child: %d", w.Code)
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+fullID+"/services", "admin", "parent-admin-password", nil); w.Code == http.StatusOK {
		t.Fatal("removed child still reachable")
	}
}

func TestChildFileForwardingUsesChunks(t *testing.T) {
	child := newChildFixture(t)
	parent, _, parentPaths := newTestController(t, "parent-admin-password")
	state, err := parent.children.newState(childServerConfig{ID: "a1b2c3d4", Name: "c", URL: child.srv.URL, Username: "admin", Password: "child-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 5*stagedChunkSize+12345)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parentPaths.UploadsDir(), "0123456789abcdef.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://parent.example/api/nodes/a1b2c3d4~n1/agent", nil)
	uploadID, err := parent.sendFileToChild(r, state, "/api/nodes/n1/agent", "0123456789abcdef.bin", path, int64(len(data)), map[string]string{"filename": "jarpilot-agent"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(child.paths.UploadsDir(), uploadID))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("forwarded file differs (err=%v, %d vs %d bytes)", err, len(got), len(data))
	}
	child.api.uploadMu.Lock()
	stage := child.api.uploads[uploadID]
	child.api.uploadMu.Unlock()
	if stage == nil || stage.fields["filename"] != "jarpilot-agent" {
		t.Fatalf("child stage = %#v", stage)
	}
	for i, digest := range stage.received {
		if digest == "" {
			t.Fatalf("chunk %d missing", i)
		}
	}
}

func TestChildNodeLoopsAreDropped(t *testing.T) {
	m := &childManager{items: map[string]*childState{}, dataDir: t.TempDir()}
	self := m.id()
	state := &childState{cfg: childServerConfig{ID: "a1b2c3d4", Name: "B"}, online: true, serverID: strings.Repeat("b", 32)}
	m.items[state.cfg.ID] = state
	m.order = []string{state.cfg.ID}
	mine, _ := json.Marshal(childNodeInfo{ID: "ffffffff", Name: "A", Path: []string{"A"}, Chain: []string{self}})
	other, _ := json.Marshal(childNodeInfo{ID: "eeeeeeee", Name: "C", Path: []string{"C"}, Chain: []string{strings.Repeat("c", 32)}, Group: "核心"})
	state.nodes = []map[string]json.RawMessage{
		{"id": json.RawMessage(`"local"`), "online": json.RawMessage("true")},
		{"id": json.RawMessage(`"bad/id"`), "online": json.RawMessage("true")},
		{"id": json.RawMessage(`"ffffffff~x"`), "child": mine},
		{"id": json.RawMessage(`"eeeeeeee~y"`), "child": other, "online": json.RawMessage("true")},
	}
	var ids []string
	for _, raw := range m.nodes() {
		var node struct {
			ID    string        `json:"id"`
			Child childNodeInfo `json:"child"`
		}
		if err := json.Unmarshal(raw, &node); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, node.ID)
		if node.ID == "a1b2c3d4~eeeeeeee~y" && (strings.Join(node.Child.Path, "/") != "B/C" || node.Child.Group != "核心" || len(node.Child.Chain) != 2) {
			t.Fatalf("nested child info = %#v", node.Child)
		}
	}
	if strings.Join(ids, ",") != "a1b2c3d4~local,a1b2c3d4~eeeeeeee~y" {
		t.Fatalf("ids = %v", ids)
	}
	if got := m.nodeIDs(); strings.Join(got, ",") != strings.Join(ids, ",") {
		t.Fatalf("nodeIDs() = %v, want %v", got, ids)
	}
	if _, child, ok := m.split("a1b2c3d4~eeeeeeee~y"); !ok || child != "eeeeeeee~y" {
		t.Fatalf("split nested id = %q %v", child, ok)
	}
	if _, _, ok := m.split("12345678~x"); ok {
		t.Fatal("unknown child prefix resolved")
	}
	if _, _, ok := m.split("n1"); ok {
		t.Fatal("local node resolved as child")
	}
}

// Every node route must be classified for child machines: either the route
// table alone governs it, or childAccessError mirrors its handler's checks.
func TestChildAccessCoversNodeRoutes(t *testing.T) {
	routeOnly := map[string]bool{
		"metrics": true, "services/+/remote-web/**": false, "services/+/nacos": true, "services/+/nacos/database": true, "nacos/database": true,
		"": true, "label": true, "sysinfo": true, "tomcat": true, "tomcat/install": true, "nacos": true, "agent": true, "jar-preflight": true,
		"agentlog": true, "export": true, "agentlog/clear": true, "services/*/logs/clear": true, "services": true, "services/*": true,
		"services/*/remove-plan": true,
	}
	mirrored := map[string]bool{
		"web-proxy": true, "web-proxy/close": true, "disks": true, "disks/dirs": true, "disks/mount": true,
		"system-packages": true, "system-packages/preflight": true, "system-packages/install": true, "system-packages/output": true, "system-packages/cancel": true,
		"terminal": true, "terminal/start": true,
		"terminal/output/+": true, "terminal/stop/+": true, "machine-files": true, "machine-files/download": true, "machine-files/download-folder": true,
		"machine-files/upload": true, "system-time": true, "machine-env": true, "services/+/remote-web/**": true, "services/+/console": true,
		"group": true, "reboot": true, "reboot/cancel": true, "nginx/**": true, "existing-service/**": true, "db/**": true, "containers": true, "binary-service": true, "jdks/**": true,
		"resource-tune": true,
	}
	for _, route := range nodeRouteTable {
		pattern := route.pattern
		if routeOnly[pattern] || mirrored[pattern] {
			continue
		}
		if strings.HasPrefix(pattern, "services/*/") || strings.HasPrefix(pattern, "services/+/") {
			// Service sub-routes: file and backup checks are mirrored by
			// action name in childAccessError; the rest use the route table.
			continue
		}
		t.Errorf("node route %q is not classified for child machines; update childAccessError and this test", pattern)
	}
}

func TestChildURLParsing(t *testing.T) {
	for raw, want := range map[string]string{
		"10.0.0.5:7700":                    "http://10.0.0.5:7700",
		"https://ops.example/jarpilot/":    "https://ops.example/jarpilot",
		"http://[2001:db8::1]:7700":        "http://[2001:db8::1]:7700",
		"ftp://10.0.0.5":                   "",
		"http://user:pass@10.0.0.5:7700":   "",
		"http://10.0.0.5:7700/?x=1":        "",
		"http://10.0.0.5:7700/a/../../etc": "",
	} {
		u, err := parseChildURL(raw)
		if want == "" {
			if err == nil {
				t.Errorf("%q accepted as %v", raw, u)
			}
			continue
		}
		if err != nil || u.String() != want {
			t.Errorf("%q => %v, %v; want %s", raw, u, err, want)
		}
	}
	_ = context.Background()
}

// Concurrent requests after the child session is lost must end with one
// session and its own CSRF token, so later changes are not refused.
func TestChildConcurrentLoginKeepsSessionAndCSRFTogether(t *testing.T) {
	child := newChildFixture(t)
	parent, _, _ := newTestController(t, "parent-admin-password")
	state, err := parent.children.newState(childServerConfig{ID: "a1b2c3d4", Name: "c", URL: child.srv.URL, Username: "admin", Password: "child-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 3; round++ {
		state.client.mu.Lock()
		state.client.session, state.client.csrf = "", ""
		state.client.mu.Unlock()
		var wg sync.WaitGroup
		errs := make(chan string, 16)
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := state.client.do(context.Background(), childRequest{method: http.MethodPost, uri: "/api/nodes/n1/services/app/restart", body: []byte(`{}`)})
				if err != nil {
					errs <- err.Error()
					return
				}
				if resp.StatusCode != http.StatusOK {
					errs <- readChildError(resp)
					return
				}
				resp.Body.Close()
			}()
		}
		wg.Wait()
		close(errs)
		for message := range errs {
			t.Fatalf("round %d: %s", round, message)
		}
	}
	// A stale 401 from an old session must not throw away a newer one.
	state.client.mu.Lock()
	current := state.client.session
	state.client.mu.Unlock()
	if err := state.client.login(context.Background(), "stale-session-value-that-is-long-enough"); err != nil {
		t.Fatal(err)
	}
	state.client.mu.Lock()
	unchanged := state.client.session == current
	state.client.mu.Unlock()
	if !unchanged {
		t.Fatal("login replaced a session that was still current")
	}
}

func TestChildConfigLoadFailureIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "children.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newChildManager(nil, dir)
	if err := m.save(); err == nil {
		t.Fatal("saved over an unreadable children.json")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "children.json"))
	if string(data) != "{broken" {
		t.Fatalf("children.json changed: %q", data)
	}
}

func TestChildRelayPassesOnlyChildCookies(t *testing.T) {
	relay := &childRelay{cookie: "jarpilot_relay_abc", cookies: map[string]bool{"jarpilot_console_1234": true, "JSESSIONID": true}}
	header := http.Header{"Cookie": {"jarpilot_console_1234=child; jarpilot_console_9999=parent-console; jarpilot_relay_abc=relay; JSESSIONID=app; other=x"}}
	relay.filterCookies(header)
	if got := header.Get("Cookie"); got != "jarpilot_console_1234=child; JSESSIONID=app" {
		t.Fatalf("forwarded cookies = %q", got)
	}
	header = http.Header{"Cookie": {"jarpilot_relay_abc=relay"}}
	relay.filterCookies(header)
	if header.Get("Cookie") != "" {
		t.Fatalf("relay cookie forwarded: %q", header.Get("Cookie"))
	}
	resp := &http.Response{Header: http.Header{"Set-Cookie": {"NEW=1; Path=/", "jarpilot_relay_abc=x"}}}
	_ = relay.rememberCookies(resp)
	if !relay.cookies["NEW"] || relay.cookies["jarpilot_relay_abc"] {
		t.Fatalf("remembered cookies = %v", relay.cookies)
	}
}

func TestChildNodeAccessHTTPPutAndOfflinePreservation(t *testing.T) {
	child := newChildFixture(t)
	parent, handler, parentPaths := newTestController(t, "parent-admin-password")
	parent.hub.mu.Lock()
	parent.hub.nodes["a"] = &nodeEntry{info: proto.NodeInfo{ID: "a", Name: "local-visible"}}
	parent.hub.nodes["b"] = &nodeEntry{info: proto.NodeInfo{ID: "b", Name: "local-hidden"}}
	parent.hub.mu.Unlock()
	stop := make(chan struct{})
	parent.children.start(stop)
	t.Cleanup(func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
	})

	add, _ := json.Marshal(map[string]string{"name": "华东下级", "url": child.srv.URL, "username": "admin", "password": "child-admin-password"})
	w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", add)
	if w.Code != http.StatusOK {
		t.Fatalf("add child: %d %s", w.Code, w.Body.String())
	}
	var view childServerView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	waitChildNodes(t, handler, "admin", "parent-admin-password", 4)

	if err := parent.accounts.create("yuliang", "operator", "yuliang-password-123"); err != nil {
		t.Fatal(err)
	}
	childN1 := view.ID + childNodeSeparator + "n1"
	childN2 := view.ID + childNodeSeparator + "n2"

	// 1. Granting child machines alone and local+child mixed machines via HTTP PUT succeeds.
	if got := basicRequest(t, handler, http.MethodPut, "/api/users/yuliang/nodes", "admin", "parent-admin-password",
		[]byte(`{"all_nodes":false,"node_ids":["`+childN1+`"]}`)); got.Code != http.StatusOK {
		t.Fatalf("grant child node via PUT: %d %s", got.Code, got.Body.String())
	}
	if got := basicRequest(t, handler, http.MethodPut, "/api/users/yuliang/nodes", "admin", "parent-admin-password",
		[]byte(`{"all_nodes":false,"node_ids":["a","`+childN1+`"]}`)); got.Code != http.StatusOK {
		t.Fatalf("grant mixed local+child nodes via PUT: %d %s", got.Code, got.Body.String())
	}

	visible := waitChildNodes(t, handler, "yuliang", "yuliang-password-123", 2)
	seen := map[string]bool{}
	for _, n := range visible {
		id, _ := n["id"].(string)
		seen[id] = true
	}
	if !seen["a"] || !seen[childN1] || seen["b"] || seen[childN2] {
		t.Fatalf("yuliang visible nodes = %v", seen)
	}
	if got := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+childN1+"/services", "yuliang", "yuliang-password-123", nil); got.Code != http.StatusOK {
		t.Fatalf("granted child node services: %d %s", got.Code, got.Body.String())
	}
	if got := basicRequest(t, handler, http.MethodGet, "/api/nodes/"+childN2+"/services", "yuliang", "yuliang-password-123", nil); got.Code != http.StatusNotFound {
		t.Fatalf("ungranted child node reachable: %d %s", got.Code, got.Body.String())
	}
	if got := basicRequest(t, handler, http.MethodGet, "/api/nodes/b/services", "yuliang", "yuliang-password-123", nil); got.Code != http.StatusNotFound {
		t.Fatalf("ungranted local node reachable: %d %s", got.Code, got.Body.String())
	}

	// 2. Nonexistent child or unknown child controller IDs are still rejected with 400.
	for _, badID := range []string{view.ID + childNodeSeparator + "nonexistent", "badchild" + childNodeSeparator + "n1"} {
		if got := basicRequest(t, handler, http.MethodPut, "/api/users/yuliang/nodes", "admin", "parent-admin-password",
			[]byte(`{"all_nodes":false,"node_ids":["`+badID+`"]}`)); got.Code != http.StatusBadRequest {
			t.Fatalf("unknown node %q accepted: %d %s", badID, got.Code, got.Body.String())
		}
	}

	// 3. Simulate parent restart before the child controller has polled/connected (state.nodes is empty).
	close(stop)
	reloadedAccounts, err := openAccounts(parentPaths.UsersFile(), &Config{UIPassword: "parent-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	reloadedHub := NewHub("token", parentPaths.NodesFile())
	reloadedHub.mu.Lock()
	reloadedHub.nodes["a"] = &nodeEntry{info: proto.NodeInfo{ID: "a", Name: "local-visible"}}
	reloadedHub.nodes["b"] = &nodeEntry{info: proto.NodeInfo{ID: "b", Name: "local-added"}}
	reloadedHub.mu.Unlock()
	restartedHandler := newHandler(reloadedHub, &Config{UIPassword: "parent-admin-password", ListenAddr: "127.0.0.1:0"}, parentPaths, nil, reloadedAccounts)

	// Keeping already-granted childN1 while adding local "b" must succeed even with state.nodes empty.
	if got := basicRequest(t, restartedHandler, http.MethodPut, "/api/users/yuliang/nodes", "admin", "parent-admin-password",
		[]byte(`{"all_nodes":false,"node_ids":["a","b","`+childN1+`"]}`)); got.Code != http.StatusOK {
		t.Fatalf("preserving offline child grant failed: %d %s", got.Code, got.Body.String())
	}
	// Ungranted childN2 is unknown while state.nodes is empty, so granting it now must fail with 400.
	if got := basicRequest(t, restartedHandler, http.MethodPut, "/api/users/yuliang/nodes", "admin", "parent-admin-password",
		[]byte(`{"all_nodes":false,"node_ids":["a","`+childN2+`"]}`)); got.Code != http.StatusBadRequest {
		t.Fatalf("ungranted offline child node accepted: %d %s", got.Code, got.Body.String())
	}
	// Once childN1 is explicitly removed by admin, re-adding it while offline must be rejected.
	if got := basicRequest(t, restartedHandler, http.MethodPut, "/api/users/yuliang/nodes", "admin", "parent-admin-password",
		[]byte(`{"all_nodes":false,"node_ids":["a","b"]}`)); got.Code != http.StatusOK {
		t.Fatalf("removing offline child grant failed: %d %s", got.Code, got.Body.String())
	}
	if got := basicRequest(t, restartedHandler, http.MethodPut, "/api/users/yuliang/nodes", "admin", "parent-admin-password",
		[]byte(`{"all_nodes":false,"node_ids":["a","`+childN1+`"]}`)); got.Code != http.StatusBadRequest {
		t.Fatalf("removed offline child grant re-accepted while still unsynced: %d %s", got.Code, got.Body.String())
	}
}

// childStages counts the upload stages a child receives, and can keep chunks
// on their way.
type childStages struct {
	mu     sync.Mutex
	counts map[string]int
	hold   bool
	older  bool // like a child before 0.68.2: refuses upload_stage=keepalive
}

func (s *childStages) count(stage string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[stage]
}

func (s *childStages) set(change func(*childStages)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

// childForward is one file being forwarded to a child, as an operation.
type childForward struct {
	t       *testing.T
	child   *childFixture
	parent  *apiServer
	stages  *childStages
	tracker *OperationTracker
	id      string
	data    []byte
	upload  string
	done    chan error
}

func startChildForward(t *testing.T, chunks int, hold, older bool) *childForward {
	t.Helper()
	f := &childForward{t: t, child: newChildFixture(t), stages: &childStages{counts: map[string]int{}, hold: hold, older: older}, done: make(chan error, 1)}
	inner := f.child.srv.Config.Handler
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stage := r.URL.Query().Get("upload_stage")
		f.stages.set(func(s *childStages) { s.counts[stage]++ })
		if stage == "keepalive" && f.stages.older {
			http.Error(w, "unknown stage", http.StatusNotFound)
			return
		}
		if stage == "chunk" {
			// The server only notices a dropped request once its body is read.
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		for stage == "chunk" {
			holding := false
			f.stages.set(func(s *childStages) { holding = s.hold })
			if !holding {
				break
			}
			select {
			case <-r.Context().Done(): // the parent dropped it
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		f.stages.set(func(s *childStages) { s.hold = false })
		front.Close()
	})
	var paths Paths
	f.parent, _, paths = newTestController(t, "parent-admin-password")
	state, err := f.parent.children.newState(childServerConfig{ID: "a1b2c3d4", Name: "c", URL: front.URL, Username: "admin", Password: "child-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	f.data = make([]byte, chunks*stagedChunkSize-7)
	if _, err := rand.Read(f.data); err != nil {
		t.Fatal(err)
	}
	const fileID = "0123456789abcdef.bin"
	path := filepath.Join(paths.UploadsDir(), fileID)
	if err := os.WriteFile(path, f.data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.tracker = f.parent.getOperations()
	r, id := f.tracker.begin(httptest.NewRequest(http.MethodPost, "http://parent.example/api/children/upgrade?id=a1b2c3d4", nil), principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	f.id = id
	f.tracker.registerFile(r, fileID)
	go func() {
		upload, err := f.parent.sendFileToChild(r, state, "/api/server/upgrade", fileID, path, int64(len(f.data)), map[string]string{"filename": "jarpilot-server"})
		f.upload = upload
		f.done <- err
	}()
	return f
}

func (f *childForward) until(what string, check func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !check(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			state := operationState(f.t, f.tracker, f.id)
			f.stages.set(func(s *childStages) { f.t.Fatalf("%s: %+v, stages %v", what, state, s.counts) })
		}
	}
}

func (f *childForward) wait() error {
	f.t.Helper()
	select {
	case err := <-f.done:
		return err
	case <-time.After(20 * time.Second):
		f.t.Fatal("forwarding did not end")
		return nil
	}
}

func (f *childForward) wantComplete() {
	f.t.Helper()
	if err := f.wait(); err != nil {
		f.t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(f.child.paths.UploadsDir(), f.upload))
	if err != nil || !bytes.Equal(got, f.data) {
		f.t.Fatalf("forwarded file differs (err=%v, %d vs %d bytes)", err, len(got), len(f.data))
	}
}

func shortChildKeepAlive(t *testing.T, interval time.Duration) {
	previous := childUploadKeepAliveInterval
	childUploadKeepAliveInterval = interval
	t.Cleanup(func() { childUploadKeepAliveInterval = previous })
}

// Pausing drops the chunks on their way to the child and sends no more; the
// child is asked now and then to keep what it has. Continuing sends the rest,
// the dropped chunks included, however often the transfer was paused.
func TestChildForwardingPausesAndContinues(t *testing.T) {
	for _, older := range []bool{false, true} {
		t.Run(fmt.Sprintf("older=%v", older), func(t *testing.T) {
			shortChildKeepAlive(t, 40*time.Millisecond)
			f := startChildForward(t, 9, true, older)
			f.until("no chunks on their way", func() bool { return f.stages.count("chunk") >= 4 })
			if f.stages.count("keepalive") != 0 {
				t.Fatal("keepalive sent by a transfer that is not paused")
			}
			// More pauses than a chunk has attempts: none may count as a failure.
			for round := 0; round < 6; round++ {
				if err := f.tracker.setPaused(f.id, true); err != nil {
					t.Fatal(err)
				}
				time.Sleep(30 * time.Millisecond)
				chunks := f.stages.count("chunk")
				if round == 0 {
					kept := f.stages.count("keepalive")
					f.until("no keepalive while paused", func() bool { return f.stages.count("keepalive") >= kept+3 })
				}
				time.Sleep(30 * time.Millisecond)
				if got := f.stages.count("chunk"); got != chunks {
					t.Fatalf("round %d: %d chunks sent while paused", round, got-chunks)
				}
				if state := operationState(t, f.tracker, f.id); !state.Paused || state.TransferBytes != 0 {
					t.Fatalf("round %d: %+v", round, state)
				}
				if err := f.tracker.setPaused(f.id, false); err != nil {
					t.Fatal(err)
				}
				f.until("chunks not sent again after continuing", func() bool { return f.stages.count("chunk") >= chunks+4 })
			}
			f.stages.set(func(s *childStages) { s.hold = false })
			f.wantComplete()
			if state := operationState(t, f.tracker, f.id); state.Pausable || state.Cancellable || state.TransferBytes != int64(len(f.data)) {
				t.Fatalf("after forwarding: %+v", state)
			}
			kept := f.stages.count("keepalive")
			time.Sleep(100 * time.Millisecond)
			if got := f.stages.count("keepalive"); got != kept || f.stages.count("cancel") != 0 {
				t.Fatalf("after forwarding: %d more keepalives, %d cancels", got-kept, f.stages.count("cancel"))
			}
		})
	}
}

// A chunk waiting for the send limit is held back by a pause too.
func TestChildForwardingPausesUnderTheSendLimit(t *testing.T) {
	f := startChildForward(t, 4, true, false)
	f.until("no chunks on their way", func() bool { return f.stages.count("chunk") >= 4 })
	if err := f.tracker.setPaused(f.id, true); err != nil {
		t.Fatal(err)
	}
	if err := f.parent.transfer.save(transferLimitSettings{Send: minTransferLimit}); err != nil {
		t.Fatal(err)
	}
	f.stages.set(func(s *childStages) { s.hold = false })
	if err := f.tracker.setPaused(f.id, false); err != nil { // now they wait for the limit
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := f.tracker.setPaused(f.id, true); err != nil {
		t.Fatal(err)
	}
	chunks := f.stages.count("chunk")
	if err := f.parent.transfer.save(transferLimitSettings{}); err != nil { // the wait for the limit is over
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := f.stages.count("chunk"); got != chunks {
		t.Fatalf("%d chunks sent while paused once the limit was lifted", got-chunks)
	}
	if err := f.tracker.setPaused(f.id, false); err != nil {
		t.Fatal(err)
	}
	f.wantComplete()
}

// Ending a paused transfer ends it at once and clears the child's staging.
func TestChildForwardingEndedWhilePausedCleansTheChild(t *testing.T) {
	f := startChildForward(t, 9, true, false)
	f.until("no chunks on their way", func() bool { return f.stages.count("chunk") >= 4 })
	if err := f.tracker.setPaused(f.id, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := f.tracker.cancel(f.id); err != nil {
		t.Fatal(err)
	}
	if err := f.wait(); err != errOperationCancelled {
		t.Fatalf("ended while paused: %v", err)
	}
	f.child.api.uploadMu.Lock()
	left := len(f.child.api.uploads)
	f.child.api.uploadMu.Unlock()
	if f.stages.count("cancel") != 1 || left != 0 {
		t.Fatalf("child staging after ending: %d cancels, %d uploads left", f.stages.count("cancel"), left)
	}
}
