package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestMachineWebProxyOpensLocalPageAndCloses(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	first := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	if first > 65472 {
		t.Skip("no room for console port range")
	}
	paths := NewPaths(t.TempDir())
	cfg := &Config{ListenAddr: "127.0.0.1:7700", ConsolePortStart: first}
	hub := NewHub("token", paths.NodesFile())
	a := &apiServer{hub: hub, cfg: cfg, sessions: newSessionStore()}
	a.consoles = newConsolePortals(a)
	defer a.consoles.Close()
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var openedService string
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionRelayOpen {
			var p proto.RelayPayload
			_ = json.Unmarshal(m.Payload, &p)
			openedService = p.Service
			if p.Address != "" {
				t.Fatal("arbitrary address forwarded")
			}
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"connected":true}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", MachineWebProxy: true, EncryptedControl: true}, conn: conn}
	issued := httptest.NewRecorder()
	if err := a.sessions.issue(issued, principal{Username: "admin", Role: "admin"}, false); err != nil {
		t.Fatal(err)
	}
	cookie := issued.Result().Cookies()[0]
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:7700"+path, strings.NewReader(body))
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		a.handleMachineWebProxy(w, r, "n", strings.HasSuffix(path, "/close"))
		return w
	}
	payload := `{"host":"127.0.0.1","port":8080,"path":"/admin/"}`
	opened := request(http.MethodPost, "/api/nodes/n/web-proxy", payload)
	if opened.Code != http.StatusOK || openedService != "@web:127.0.0.1:8080" || !strings.Contains(opened.Body.String(), `"ticket"`) {
		t.Fatalf("open: %d %s service=%s", opened.Code, opened.Body.String(), openedService)
	}
	list := request(http.MethodGet, "/api/nodes/n/web-proxy", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), strconv.Itoa(first)) {
		t.Fatalf("list: %d %s", list.Code, list.Body.String())
	}
	views := a.consoles.machineWebPortals("n")
	if len(views) != 1 || time.Until(views[0].IdleAt) < 9*time.Minute || time.Until(views[0].ExpiresAt) < 119*time.Minute {
		t.Fatalf("wrong idle or lifetime limit: %+v", views)
	}
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	a.consoles.webConnState("n\x00@web:127.0.0.1:8080", client, http.StateNew)
	views = a.consoles.machineWebPortals("n")
	if views[0].Clients != 1 || !views[0].IdleAt.IsZero() {
		t.Fatalf("active connection still counted idle: %+v", views)
	}
	a.consoles.webConnState("n\x00@web:127.0.0.1:8080", client, http.StateClosed)
	views = a.consoles.machineWebPortals("n")
	if views[0].Clients != 0 || views[0].IdleAt.IsZero() {
		t.Fatalf("idle timer did not restart: %+v", views)
	}
	clients := make([]net.Conn, 0, machineWebMaxClients)
	peers := make([]net.Conn, 0, machineWebMaxClients)
	for i := 0; i < machineWebMaxClients; i++ {
		connected, other := net.Pipe()
		clients = append(clients, connected)
		peers = append(peers, other)
		a.consoles.webConnState("n\x00@web:127.0.0.1:8080", connected, http.StateNew)
	}
	if got := a.consoles.machineWebPortals("n")[0].Clients; got != machineWebMaxClients {
		t.Fatalf("concurrent web connections=%d, want %d", got, machineWebMaxClients)
	}
	extra, extraPeer := net.Pipe()
	defer extraPeer.Close()
	a.consoles.webConnState("n\x00@web:127.0.0.1:8080", extra, http.StateNew)
	_ = extraPeer.SetReadDeadline(time.Now().Add(time.Second))
	var data [1]byte
	if _, err := extraPeer.Read(data[:]); err == nil || a.consoles.machineWebPortals("n")[0].Clients != machineWebMaxClients {
		t.Fatalf("web connection limit not enforced: %v", err)
	}
	for i, connected := range clients {
		a.consoles.webConnState("n\x00@web:127.0.0.1:8080", connected, http.StateClosed)
		_ = connected.Close()
		_ = peers[i].Close()
	}
	closed := request(http.MethodPost, "/api/nodes/n/web-proxy/close", payload)
	if closed.Code != http.StatusOK || len(a.consoles.machineWebPortals("n")) != 0 || len(a.consoles.tickets) != 0 {
		t.Fatalf("close: %d %s", closed.Code, closed.Body.String())
	}
	bad := request(http.MethodPost, "/api/nodes/n/web-proxy", `{"host":"127.0.0.1","port":8080,"path":"//evil"}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("unsafe path: %d", bad.Code)
	}
}

func TestMachineWebActionWithoutMachineListMenu(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "token", UIPassword: "admin-password-123", ListenAddr: "127.0.0.1:7700"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.saveRole(roleDefinition{ID: "web_ops", Name: "网页代理", Base: "viewer", Menus: []string{"monitoring"}, Actions: []string{"machine.web"}}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("web_user", "web_ops", "web-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("web_user", true, nil); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(message *proto.Message) error {
		conn.pendingMu.Lock()
		waiter := conn.pending[message.ID]
		delete(conn.pending, message.ID)
		conn.pendingMu.Unlock()
		waiter <- &proto.Message{OK: true, Data: json.RawMessage(`{"connected":true}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", MachineWebProxy: true, EncryptedControl: true}, conn: conn}
	handler := newHandler(hub, cfg, paths, nil, accounts)
	defer handler.(*handlerWithConsoles).consoles.Close()
	r := httptest.NewRequest(http.MethodGet, "/api/nodes/n/web-proxy", nil)
	r.SetBasicAuth("web_user", "web-password-123")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"proxies"`) {
		t.Fatalf("independent web permission denied: %d %s", w.Code, w.Body.String())
	}
	login := httptest.NewRequest(http.MethodPost, "http://console.example/api/login", strings.NewReader(`{"username":"web_user","password":"web-password-123"}`))
	login.Header.Set("Content-Type", "application/json")
	loginResponse := httptest.NewRecorder()
	handler.ServeHTTP(loginResponse, login)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("user login: %d %s", loginResponse.Code, loginResponse.Body.String())
	}
	cookie := loginResponse.Result().Cookies()[0]
	me := httptest.NewRequest(http.MethodGet, "http://console.example/api/me", nil)
	me.AddCookie(cookie)
	meResponse := httptest.NewRecorder()
	handler.ServeHTTP(meResponse, me)
	var identity struct {
		CSRF string `json:"csrf"`
	}
	if meResponse.Code != http.StatusOK || json.Unmarshal(meResponse.Body.Bytes(), &identity) != nil || identity.CSRF == "" {
		t.Fatalf("user session: %d %s", meResponse.Code, meResponse.Body.String())
	}
	open := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/web-proxy", strings.NewReader(`{"host":"127.0.0.1","port":8080,"path":"/"}`))
	open.AddCookie(cookie)
	open.Header.Set("X-JarPilot-CSRF", identity.CSRF)
	open.Header.Set("Origin", "http://console.example")
	openResponse := httptest.NewRecorder()
	handler.ServeHTTP(openResponse, open)
	var opened struct {
		Ticket string `json:"ticket"`
	}
	if openResponse.Code != http.StatusOK || json.Unmarshal(openResponse.Body.Bytes(), &opened) != nil || opened.Ticket == "" {
		t.Fatalf("non-admin web open: %d %s", openResponse.Code, openResponse.Body.String())
	}
	exchange := httptest.NewRequest(http.MethodPost, "http://console.example"+consoleLoginPath, strings.NewReader(url.Values{"ticket": {opened.Ticket}}.Encode()))
	exchange.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	exchangeResponse := httptest.NewRecorder()
	handler.(*handlerWithConsoles).consoles.exchangeTicket(exchangeResponse, exchange, "n", "@web:127.0.0.1:8080")
	if exchangeResponse.Code != http.StatusSeeOther {
		t.Fatalf("non-admin page ticket denied: %d %s", exchangeResponse.Code, exchangeResponse.Body.String())
	}
	if err := accounts.setNodeAccess("web_user", false, nil); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("web action bypassed node access: %d", w.Code)
	}
}
