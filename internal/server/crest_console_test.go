package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestCrestConsoleRequiresRoleRunningAgentAndDerivedRelay(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	if port > 65472 {
		t.Skip("ephemeral port outside console range")
	}
	paths := NewPaths(t.TempDir())
	cfg := &Config{ListenAddr: "127.0.0.1:7700", ConsolePortStart: port}
	hub := NewHub("token", paths.NodesFile())
	a := &apiServer{hub: hub, cfg: cfg, sessions: newSessionStore()}
	a.consoles = newConsolePortals(a)
	defer a.consoles.Close()
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	running := false
	var relayTarget proto.RelayPayload
	conn.writeFn = func(m *proto.Message) error {
		var data json.RawMessage
		switch m.Action {
		case proto.ActionNginxGet:
			if running {
				data = json.RawMessage(`{"configured":true,"running":true,"config":{"type":"crest"}}`)
			} else {
				data = json.RawMessage(`{"configured":true,"running":false,"config":{"type":"crest"}}`)
			}
		case proto.ActionCrestConsoleInfo:
			data = json.RawMessage(`{"path":"/ui?token=test-secret"}`)
		case proto.ActionRelayOpen:
			if err := json.Unmarshal(m.Payload, &relayTarget); err != nil {
				t.Fatal(err)
			}
			data = json.RawMessage(`{"connected":true}`)
		case proto.ActionRelayClose:
			data = json.RawMessage(`{"closed":true}`)
		default:
			t.Fatalf("unexpected action %s", m.Action)
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{CrestConsole: true}, conn: conn}
	open := func(role string) *httptest.ResponseRecorder {
		r := withPrincipal(httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/nodes/n/nginx/console", nil), principal{Role: role})
		issued := httptest.NewRecorder()
		if err := a.sessions.issue(issued, principal{Username: role, Role: role}, false); err != nil {
			t.Fatal(err)
		}
		r.AddCookie(issued.Result().Cookies()[0])
		w := httptest.NewRecorder()
		a.handleCrestConsole(w, r, "n")
		return w
	}
	if got := open("operator"); got.Code != http.StatusForbidden {
		t.Fatalf("operator: %d", got.Code)
	}
	if got := open("developer"); got.Code != http.StatusConflict {
		t.Fatalf("stopped: %d", got.Code)
	}
	running = true
	if got := open("developer"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `/ui?token=test-secret`) {
		t.Fatalf("developer: %d %s", got.Code, got.Body.String())
	}
	if relayTarget.Service != "@crest" || relayTarget.Address != "" {
		t.Fatalf("unrestricted relay target: %+v", relayTarget)
	}
	hub.nodes["n"].info.CrestConsole = false
	if got := open("admin"); got.Code != http.StatusConflict {
		t.Fatalf("old Agent: %d", got.Code)
	}
	if roleMayMutate("operator", http.MethodPost, "/api/nodes/n/nginx/console") {
		t.Fatal("operator route permission")
	}
}
