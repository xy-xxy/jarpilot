package agent

import (
	"encoding/json"
	"net"
	"testing"

	"jarpilot/internal/proto"
)

func TestDatabaseProxyRelayUsesSavedConnectionOnly(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	manager := NewDBManager(dir)
	if err := manager.Set(proto.DBConn{Name: "main", Type: "mysql", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}); err != nil {
		t.Fatal(err)
	}
	c := &Connector{cfg: &AgentConfig{}, dbmgr: manager}
	defer func() {
		for id := range c.relays {
			if conn := c.takeRelay(id); conn != nil {
				conn.Close()
			}
		}
	}()
	call := func(p proto.RelayPayload) error {
		raw, _ := json.Marshal(p)
		_, err := c.handleRelay(proto.ActionRelayOpen, raw)
		return err
	}
	if err := call(proto.RelayPayload{ID: "first", Service: "@db:main", Address: "127.0.0.1:22"}); err == nil {
		t.Fatal("controller overrode saved destination")
	}
	if err := call(proto.RelayPayload{ID: "second", Service: "@db:missing"}); err == nil {
		t.Fatal("unknown DB connection accepted")
	}
	if err := call(proto.RelayPayload{ID: "third", Service: "@db:main"}); err != nil {
		t.Fatalf("saved DB relay failed: %v", err)
	}
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	accepted.Close()
}
