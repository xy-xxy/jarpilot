package agent

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"jarpilot/internal/proto"
)

func TestControlWebSocketUsesPathAndHMAC(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{Token: "shared-secret", ControlWSPath: "/jarpilot"}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := c.prepareControlWSListener("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { c.ServeControlWSListener(ln, stop); close(done) }()
	t.Cleanup(func() {
		close(stop)
		ln.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	url := "ws://" + ln.Addr().String() + "/jarpilot/ws/control"
	ws, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn := proto.NewWSStreamConn(ws)
	defer conn.Close()
	reader, err := proto.TCPClientAuth(conn, cfg.Token)
	if err != nil {
		t.Fatal(err)
	}
	line, err := proto.ReadLine(reader, proto.MaxMessageSize)
	if err != nil {
		t.Fatal(err)
	}
	var msg proto.Message
	if err := json.Unmarshal(line, &msg); err != nil || msg.Type != proto.TypeRegister || msg.Node == nil || !msg.Node.ControlFiles || !msg.Node.ServiceConsole || !msg.Node.MachineEnv {
		t.Fatalf("invalid WS registration: %+v %v", msg, err)
	}
	if _, _, err := websocket.DefaultDialer.Dial("ws://"+ln.Addr().String()+"/wrong/ws/control", nil); err == nil {
		t.Fatal("wrong WebSocket path was accepted")
	}
}
