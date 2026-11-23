package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"jarpilot/internal/proto"
)

func TestServiceConsoleUsesAgentRelayAndBrowserSession(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			upgraded, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer upgraded.Close()
			_, payload, err := upgraded.ReadMessage()
			if err == nil {
				_ = upgraded.WriteMessage(websocket.TextMessage, payload)
			}
			return
		}
		if r.URL.Path != "/nacos/" || strings.Contains(r.Header.Get("Cookie"), sessionCookieName) || strings.Contains(r.Header.Get("Cookie"), "jarpilot_console_") {
			http.Error(w, "wrong upstream request", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "native-console")
	}))
	defer backend.Close()
	backendURL, _ := url.Parse(backend.URL)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	firstPort := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	if firstPort > 65472 {
		t.Skip("ephemeral port outside console test range")
	}
	paths := NewPaths(t.TempDir())
	cfg := &Config{ListenAddr: "127.0.0.1:7700", ConsolePortStart: firstPort}
	hub := NewHub("token", paths.NodesFile())
	a := &apiServer{hub: hub, cfg: cfg, sessions: newSessionStore()}
	a.consoles = newConsolePortals(a)
	defer a.consoles.Close()
	var mu sync.Mutex
	connections := map[string]net.Conn{}
	relayOpens := 0
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(m *proto.Message) error {
		go func() {
			var raw json.RawMessage
			var callErr error
			switch m.Action {
			case proto.ActionGet:
				raw = json.RawMessage(`{"spec":{"name":"nacos","kind":"nacos","nacos_major":2},"status":{"name":"nacos","state":"running"}}`)
			case proto.ActionRelayOpen, proto.ActionRelayRead, proto.ActionRelayWrite, proto.ActionRelayClose:
				var p proto.RelayPayload
				_ = json.Unmarshal(m.Payload, &p)
				var reply any
				switch m.Action {
				case proto.ActionRelayOpen:
					mu.Lock()
					relayOpens++
					mu.Unlock()
					if p.Service != "nacos" || p.Address != "" {
						callErr = io.ErrUnexpectedEOF
						break
					}
					var upstream net.Conn
					upstream, callErr = net.DialTimeout("tcp", backendURL.Host, time.Second)
					if callErr == nil {
						mu.Lock()
						connections[p.ID] = upstream
						mu.Unlock()
					}
					reply = map[string]bool{"connected": true}
				case proto.ActionRelayWrite:
					mu.Lock()
					upstream := connections[p.ID]
					mu.Unlock()
					_, callErr = upstream.Write(p.Data)
					reply = map[string]bool{"written": true}
				case proto.ActionRelayRead:
					mu.Lock()
					upstream := connections[p.ID]
					mu.Unlock()
					buf := make([]byte, p.Max)
					_ = upstream.SetReadDeadline(time.Now().Add(time.Second))
					var n int
					n, callErr = upstream.Read(buf)
					reply = proto.RelayReadResult{Data: buf[:n], EOF: callErr == io.EOF}
					if callErr == io.EOF {
						callErr = nil
					}
				case proto.ActionRelayClose:
					mu.Lock()
					if connections[p.ID] != nil {
						_ = connections[p.ID].Close()
						delete(connections, p.ID)
					}
					mu.Unlock()
					reply = map[string]bool{"closed": true}
				}
				raw, _ = json.Marshal(reply)
			}
			response := &proto.Message{ID: m.ID, OK: callErr == nil, Data: raw}
			if callErr != nil {
				response.Error = callErr.Error()
			}
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- response
			}
		}()
		return nil
	}
	// Earlier forward TCP builds can relay consoles but did not advertise the capability.
	hub.nodes["node"] = &nodeEntry{info: proto.NodeInfo{}, conn: conn}
	issued := httptest.NewRecorder()
	if err := a.sessions.issue(issued, principal{Username: "dev", Role: "developer"}, false); err != nil {
		t.Fatal(err)
	}
	cookie := issued.Result().Cookies()[0]
	openRequest := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/nodes/node/services/nacos/console", nil)
	openRequest.AddCookie(cookie)
	openResponse := httptest.NewRecorder()
	a.handleServiceConsole(openResponse, openRequest, "node", "nacos")
	if openResponse.Code != http.StatusOK {
		t.Fatalf("open status %d: %s", openResponse.Code, openResponse.Body.String())
	}
	var opened map[string]string
	if err := json.Unmarshal(openResponse.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	secureRequest := httptest.NewRequest(http.MethodPost, "https://127.0.0.1:7700/api/nodes/node/services/nacos/console", nil)
	secureRequest.AddCookie(cookie)
	secureResponse := httptest.NewRecorder()
	a.handleServiceConsole(secureResponse, secureRequest, "node", "nacos")
	if secureResponse.Code != http.StatusOK || !strings.Contains(secureResponse.Body.String(), `"url":"https://`) {
		t.Fatalf("HTTPS panel was downgraded: %d %s", secureResponse.Code, secureResponse.Body.String())
	}
	parsed, err := url.Parse(opened["url"])
	if err != nil || parsed.Path != "/nacos/" || parsed.Port() == strconv.Itoa(7700) {
		t.Fatalf("wrong native console URL: %q, %v", opened["url"], err)
	}
	client := &http.Client{Timeout: 6 * time.Second}
	if opened["ticket"] == "" {
		t.Fatal("console open did not return a one-time ticket")
	}
	portal := "http://" + parsed.Host
	bridge, err := client.Get(portal + consoleLoginPath)
	if err != nil {
		t.Fatal(err)
	}
	bridgeBody, _ := io.ReadAll(bridge.Body)
	_ = bridge.Body.Close()
	if bridge.StatusCode != http.StatusOK || !strings.Contains(bridge.Header.Get("Content-Security-Policy"), "form-action 'self'") || !strings.Contains(string(bridgeBody), "location.hash.slice(1)") {
		t.Fatalf("console bridge: status %d, CSP %q, body %q", bridge.StatusCode, bridge.Header.Get("Content-Security-Policy"), bridgeBody)
	}
	noRedirect := &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	exchanged, err := noRedirect.PostForm(portal+consoleLoginPath, url.Values{"ticket": {opened["ticket"]}})
	if err != nil {
		t.Fatal(err)
	}
	_ = exchanged.Body.Close()
	if exchanged.StatusCode != http.StatusSeeOther || exchanged.Header.Get("Location") != "/nacos/" || len(exchanged.Cookies()) != 1 {
		t.Fatalf("ticket exchange: status %d, location %q, cookies %v", exchanged.StatusCode, exchanged.Header.Get("Location"), exchanged.Cookies())
	}
	portalCookie := exchanged.Cookies()[0]
	if portalCookie.Name != consoleCookieName("node", "nacos") || !portalCookie.HttpOnly || portalCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("invalid portal cookie: %+v", portalCookie)
	}
	replay, err := noRedirect.PostForm(portal+consoleLoginPath, url.Values{"ticket": {opened["ticket"]}})
	if err != nil {
		t.Fatal(err)
	}
	_ = replay.Body.Close()
	if replay.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ticket replay status %d", replay.StatusCode)
	}
	portalRequest, _ := http.NewRequest(http.MethodGet, opened["url"], nil)
	portalRequest.AddCookie(portalCookie)
	portalResponse, err := client.Do(portalRequest)
	if err != nil {
		t.Fatal(err)
	}
	portalBody, _ := io.ReadAll(portalResponse.Body)
	_ = portalResponse.Body.Close()
	if portalResponse.StatusCode != http.StatusOK || string(portalBody) != "native-console" {
		t.Fatalf("portal status %d body %q", portalResponse.StatusCode, portalBody)
	}
	mu.Lock()
	firstOpens := relayOpens
	mu.Unlock()
	reused, err := client.Do(portalRequest.Clone(portalRequest.Context()))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, reused.Body)
	_ = reused.Body.Close()
	mu.Lock()
	secondOpens := relayOpens
	mu.Unlock()
	if reused.StatusCode != http.StatusOK || secondOpens != firstOpens {
		t.Fatalf("portal did not reuse Agent relay: first=%d second=%d status=%d", firstOpens, secondOpens, reused.StatusCode)
	}
	denied, err := client.Get(opened["url"])
	if err != nil {
		t.Fatal(err)
	}
	_ = denied.Body.Close()
	if denied.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated proxy status %d", denied.StatusCode)
	}
	request, _ := http.NewRequest(http.MethodGet, opened["url"], nil)
	request.AddCookie(cookie)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || string(body) != "native-console" {
		t.Fatalf("proxy status %d body %q", response.StatusCode, body)
	}
	wsURL := "ws://" + parsed.Host + "/ws"
	wsHeaders := http.Header{"Origin": []string{"http://" + parsed.Host}, "Cookie": []string{cookie.Name + "=" + cookie.Value}}
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatalf("native console websocket failed: %v", err)
	}
	defer ws.Close()
	if err := ws.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	_, echoed, err := ws.ReadMessage()
	if err != nil || string(echoed) != "ping" {
		t.Fatalf("websocket echo %q: %v", echoed, err)
	}
	a.sessions.revoke(openRequest)
	portalRequest, _ = http.NewRequest(http.MethodGet, opened["url"], nil)
	portalRequest.AddCookie(portalCookie)
	portalResponse, err = client.Do(portalRequest)
	if err != nil {
		t.Fatal(err)
	}
	_ = portalResponse.Body.Close()
	if portalResponse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked session portal status %d", portalResponse.StatusCode)
	}
}
