package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestDatabaseProxySessionsRandomPortsAndExpiry(t *testing.T) {
	m := newDatabaseProxyManager(nil)
	defer m.Close()
	if _, err := m.Start("n", "main", nil); err == nil {
		t.Fatal("empty source allowlist accepted")
	}
	if _, err := m.Start("n", "main", []string{"0.0.0.0/0"}); err == nil {
		t.Fatal("unrestricted source accepted")
	}
	first, err := m.Start("n", "main", []string{"127.0.0.1", "192.168.1.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(first.ExpiresAt) < 119*time.Minute {
		t.Fatalf("active proxy still expires too soon: %v", first.ExpiresAt)
	}
	second, err := m.Start("n", "other", []string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Port == second.Port || first.ID == second.ID || len(m.Status()) != 2 {
		t.Fatalf("sessions overlap: %+v %+v", first, second)
	}
	if _, err := m.Start("n", "main", []string{"127.0.0.1"}); err == nil {
		t.Fatal("duplicate connection accepted")
	}
	if !proxySourceAllowed("127.0.0.1:1111", first.Allowed) || !proxySourceAllowed("192.168.1.7:1111", first.Allowed) || proxySourceAllowed("192.168.2.7:1111", first.Allowed) {
		t.Fatal("source allowlist failed")
	}
	m.mu.Lock()
	m.sessions[first.ID].lastActivity = time.Now().Add(-databaseProxyIdle - time.Second)
	m.mu.Unlock()
	m.expireIdle(m.sessions[first.ID])
	if len(m.Status()) != 1 {
		t.Fatal("idle expiration affected another connection")
	}
	third, err := m.Start("n", "main", []string{"127.0.0.1"})
	if err != nil || third.Port == first.Port || third.Port == second.Port {
		t.Fatalf("reopen failed: %+v %v", third, err)
	}
	if !m.Stop(second.ID) || m.Stop(second.ID) || len(m.Status()) != 1 {
		t.Fatal("individual close failed")
	}
	m.Close()
	if len(m.Status()) != 0 {
		t.Fatal("shutdown left proxy open")
	}
	if _, err := m.Start("n", "another", []string{"127.0.0.1"}); err == nil {
		t.Fatal("proxy started after shutdown")
	}
}

func TestDatabaseProxyAPIRequiresSuperAdminAndSourceRestriction(t *testing.T) {
	a := &apiServer{dbProxy: newDatabaseProxyManager(nil)}
	defer a.dbProxy.Close()
	request := func(role, method, body string) int {
		r := withPrincipal(httptest.NewRequest(method, "/api/db-proxy", strings.NewReader(body)), principal{Role: role})
		w := httptest.NewRecorder()
		a.handleDatabaseProxy(w, r)
		return w.Code
	}
	if code := request("manager", http.MethodGet, ""); code != http.StatusForbidden {
		t.Fatalf("manager status = %d", code)
	}
	if code := request("manager", http.MethodPost, `{"node_id":"n","connection":"main","allowed":["127.0.0.1"]}`); code != http.StatusForbidden {
		t.Fatalf("manager start = %d", code)
	}
	if code := request("admin", http.MethodPost, `{"node_id":"n","connection":"main","allowed":[]}`); code != http.StatusBadRequest {
		t.Fatalf("unrestricted start = %d", code)
	}
}

func TestDatabaseProxyRoleGrantAndNodeScope(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.saveRole(roleDefinition{ID: "dbproxy", Name: "数据库代理", Base: "viewer", Menus: []string{"database"}, Actions: []string{"database.proxy"}}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("worker", "dbproxy", "worker-password-123"); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{accounts: accounts, hub: NewHub("token", paths.NodesFile()), dbProxy: newDatabaseProxyManager(nil)}
	defer a.dbProxy.Close()
	p := principal{Username: "worker", Role: "viewer", RoleID: "dbproxy"}
	if got := a.roleOf(withPrincipal(httptest.NewRequest(http.MethodPost, "/api/db-proxy", nil), p)); got != "manager" {
		t.Fatalf("granted operation still uses %s", got)
	}
	r := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/db-proxy", nil), p)
	w := httptest.NewRecorder()
	a.handleDatabaseProxy(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("granted role cannot list own proxies: %d %s", w.Code, w.Body.String())
	}
	body := `{"node_id":"hidden","connection":"mysql","allowed":["127.0.0.1"]}`
	r = withPrincipal(httptest.NewRequest(http.MethodPost, "/api/db-proxy", strings.NewReader(body)), p)
	w = httptest.NewRecorder()
	a.handleDatabaseProxy(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("role bypassed node access: %d %s", w.Code, w.Body.String())
	}
	handler := newHandler(a.hub, &Config{ListenAddr: "127.0.0.1:7700"}, paths, nil, accounts)
	defer handler.(*handlerWithConsoles).consoles.Close()
	defer handler.(*handlerWithConsoles).consoles.api.dbProxy.Close()
	httpRequest := httptest.NewRequest(http.MethodPost, "http://console.test/api/db-proxy", strings.NewReader(`{"node_id":"hidden","connection":"mysql","allowed":["127.0.0.1"]}`))
	httpRequest.SetBasicAuth("worker", "worker-password-123")
	httpRequest.Header.Set("Origin", "http://console.test")
	httpResult := httptest.NewRecorder()
	handler.ServeHTTP(httpResult, httpRequest)
	if httpResult.Code != http.StatusNotFound {
		t.Fatalf("HTTP middleware denied granted role or bypassed node access: %d %s", httpResult.Code, httpResult.Body.String())
	}
}

func TestDatabaseProxyStopReleasesPort(t *testing.T) {
	m := newDatabaseProxyManager(nil)
	view, err := m.Start("n", "main", []string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if !m.Stop(view.ID) {
		t.Fatal("stop failed")
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(view.Port)))
	if err != nil {
		t.Fatalf("port not released: %v", err)
	}
	listener.Close()
}

func TestDatabaseProxyRejectsSQLiteConnection(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(m *proto.Message) error {
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		if m.Action == proto.ActionDBList {
			data, _ := json.Marshal(map[string]any{
				"conns": []proto.DBConn{{Name: "local-db", Type: "sqlite", DBName: "/var/lib/app.db"}},
			})
			ch <- &proto.Message{OK: true, Data: data}
			return nil
		}
		t.Errorf("unexpected Agent action %s for SQLite proxy attempt", m.Action)
		ch <- &proto.Message{OK: false, Error: "unexpected"}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{
		info: proto.NodeInfo{ID: "n", Name: "n", EncryptedControl: true},
		conn: conn,
	}
	a := &apiServer{hub: hub, dbProxy: newDatabaseProxyManager(hub)}
	defer a.dbProxy.Close()

	r := withPrincipal(
		httptest.NewRequest(http.MethodPost, "/api/db-proxy", strings.NewReader(`{"node_id":"n","connection":"local-db","allowed":["127.0.0.1"]}`)),
		principal{Role: "admin"},
	)
	w := httptest.NewRecorder()
	a.handleDatabaseProxy(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "SQLite 是本机文件数据库，不支持开启网络端口代理") {
		t.Fatalf("SQLite proxy request got %d: %s", w.Code, w.Body.String())
	}
}
