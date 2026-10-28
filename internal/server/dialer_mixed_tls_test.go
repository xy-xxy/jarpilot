package server

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func TestOneDialEndpointUsesTLSAndAnotherUsesPlainTCP(t *testing.T) {
	testServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer testServer.Close()
	pool := x509.NewCertPool()
	pool.AddCert(testServer.Certificate())
	tlsListener, err := tls.Listen("tcp", "127.0.0.1:0", testServer.TLS)
	if err != nil {
		t.Fatal(err)
	}
	defer tlsListener.Close()
	plainListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer plainListener.Close()

	serve := func(listener net.Listener) <-chan error {
		result := make(chan error, 1)
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				result <- err
				return
			}
			defer conn.Close()
			if err := proto.TCPServerAuth(conn, bufio.NewReader(conn), "shared-token"); err != nil {
				result <- err
				return
			}
			register, _ := json.Marshal(proto.Message{Type: proto.TypeRegister, Node: &proto.NodeInfo{ID: "node-1", Name: "agent"}})
			_, err = conn.Write(append(register, '\n'))
			result <- err
		}()
		return result
	}
	hub := NewHub("shared-token", filepath.Join(t.TempDir(), "nodes.json"))
	d := &Dialer{hub: hub, token: "shared-token", tlsConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}
	for _, tt := range []struct {
		endpoint string
		listener net.Listener
	}{
		{"tls://" + tlsListener.Addr().String(), tlsListener},
		{plainListener.Addr().String(), plainListener},
	} {
		result := serve(tt.listener)
		if err := d.dialOnce(tt.endpoint, make(chan struct{})); err != nil {
			t.Fatalf("dial %s: %v", tt.endpoint, err)
		}
		if err := <-result; err != nil {
			t.Fatalf("peer %s: %v", tt.endpoint, err)
		}
	}
}
