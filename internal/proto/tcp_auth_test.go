package proto

import (
	"bufio"
	"bytes"
	"net"
	"sync"
	"testing"
)

func TestTCPAuthMutualHMAC(t *testing.T) {
	for _, tc := range []struct {
		name, clientToken, agentToken string
		wantErr                       bool
	}{
		{"matching secret", "shared-secret", "shared-secret", false},
		{"mismatched secret", "wrong-secret", "shared-secret", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			controllerPipe, agentPipe := net.Pipe()
			controller := &recordingConn{Conn: controllerPipe}
			agent := &recordingConn{Conn: agentPipe}
			t.Cleanup(func() { _ = controller.Close(); _ = agent.Close() })
			serverResult := make(chan error, 1)
			go func() {
				defer agent.Close()
				serverResult <- TCPServerAuth(agent, bufio.NewReader(agent), tc.agentToken)
			}()
			_, clientErr := TCPClientAuth(controller, tc.clientToken)
			serverErr := <-serverResult
			if (clientErr != nil) != tc.wantErr || (serverErr != nil) != tc.wantErr {
				t.Fatalf("client auth error=%v, server auth error=%v, wantErr=%v", clientErr, serverErr, tc.wantErr)
			}
			if !tc.wantErr {
				wire := append(controller.recorded(), agent.recorded()...)
				if bytes.Contains(wire, []byte(tc.clientToken)) {
					t.Fatal("shared secret was sent on the wire")
				}
			}
		})
	}
}

type recordingConn struct {
	net.Conn
	mu     sync.Mutex
	writes bytes.Buffer
}

func (c *recordingConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	_, _ = c.writes.Write(p)
	c.mu.Unlock()
	return c.Conn.Write(p)
}

func (c *recordingConn) recorded() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.writes.Bytes()...)
}

func TestTCPAuthProofChangesWithNoncesAndRole(t *testing.T) {
	clientNonce := make([]byte, 32)
	serverNonce1 := make([]byte, 32)
	serverNonce2 := make([]byte, 32)
	serverNonce2[0] = 1
	first := tcpAuthMAC("secret", "controller", clientNonce, serverNonce1)
	if first == tcpAuthMAC("secret", "controller", clientNonce, serverNonce2) {
		t.Fatal("proof did not change when server nonce changed")
	}
	if first == tcpAuthMAC("secret", "agent", clientNonce, serverNonce1) {
		t.Fatal("controller and agent proofs must be role-separated")
	}
}
