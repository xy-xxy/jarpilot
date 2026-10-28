package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestExplicitLegacyDialAndHMACDial(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "hmac"
		if legacy {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			peerResult := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					peerResult <- err
					return
				}
				defer conn.Close()
				r := bufio.NewReader(conn)
				if legacy {
					line, err := proto.ReadLine(r, proto.MaxTokenSize)
					if err != nil || string(line) != "shared-token\n" {
						peerResult <- fmt.Errorf("legacy token line=%q err=%v", line, err)
						return
					}
				} else if err := proto.TCPServerAuth(conn, r, "shared-token"); err != nil {
					peerResult <- err
					return
				}
				reg, _ := json.Marshal(proto.Message{Type: proto.TypeRegister, Node: &proto.NodeInfo{ID: "node-1", Name: "test-agent"}})
				_, err = conn.Write(append(reg, '\n'))
				peerResult <- err
			}()
			dir := t.TempDir()
			hub := NewHub("shared-token", filepath.Join(dir, "nodes.json"))
			d := &Dialer{hub: hub, token: "shared-token"}
			endpoint := listener.Addr().String()
			if legacy {
				endpoint = "legacy://" + endpoint
			}
			if err := d.dialOnce(endpoint, make(chan struct{})); err != nil {
				t.Fatal(err)
			}
			if err := <-peerResult; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLegacyDialEndpointNormalization(t *testing.T) {
	for _, ep := range []string{"legacy://127.0.0.1:7720", "legacy://via://node-1/10.0.0.2:7720", "tls://127.0.0.1:7720", "tls://via://node-1/10.0.0.2:7720", "legacy://tls://via://node-1/10.0.0.2:7720"} {
		if got := normalizeDialEndpoint(ep); got != ep {
			t.Fatalf("normalizeDialEndpoint(%q)=%q", ep, got)
		}
	}
	for _, bad := range []string{"legacy://", "legacy://legacy://127.0.0.1:7720", "legacy://host", "tls://", "tls://tls://127.0.0.1:7720", "tls://legacy://127.0.0.1:7720"} {
		if got := normalizeDialEndpoint(bad); got != "" {
			t.Fatalf("invalid legacy endpoint %q accepted as %q", bad, got)
		}
	}
	if target, legacy := splitLegacyEndpoint("legacy://127.0.0.1:7720"); !legacy || !strings.HasPrefix(target, "127.0.0.1:") {
		t.Fatal("legacy prefix was not removed")
	}
}

func TestPathControlEndpointNormalization(t *testing.T) {
	for _, endpoint := range []string{
		"192.168.1.186:7777/jarpilot",
		"via://jump/172.163.12.22:7777/jarpilot",
		"tls://via://jump/172.163.12.22:7777/jarpilot",
		"wss://agent.example:7777/jarpilot/ws/control",
	} {
		if got := normalizeDialEndpoint(endpoint); got != endpoint {
			t.Fatalf("path endpoint %q normalized to %q", endpoint, got)
		}
	}
	for _, bad := range []string{"host:abc/jarpilot", "host:7777/../admin", "via://jump/host:7777/%2e%2e", "ws://host:7777/jarpilot?token=x", "legacy://via://jump/host:7777/jarpilot"} {
		if got := normalizeDialEndpoint(bad); got != "" {
			t.Fatalf("invalid path endpoint %q accepted as %q", bad, got)
		}
	}
	url, address, ok := controlWebTarget("172.163.12.22:7777/jarpilot", true)
	if !ok || url != "wss://172.163.12.22:7777/jarpilot/ws/control" || address != "172.163.12.22:7777" {
		t.Fatalf("wrong WebSocket target: %q %q %v", url, address, ok)
	}
}

func TestLegacyDialCanBeToggledFromAdminAPI(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("shared-token", paths.NodesFile())
	dialer := NewDialer(hub, "shared-token", paths.DialAgents(), []string{"127.0.0.1:1"})
	h := NewHandler(hub, &Config{UIPassword: "admin"}, paths, dialer)
	for _, want := range []string{"legacy://127.0.0.1:1", "127.0.0.1:1"} {
		current := dialer.List()[0]
		r := httptest.NewRequest(http.MethodPost, "/api/dial/legacy", strings.NewReader(`{"endpoint":"`+current+`"}`))
		r.SetBasicAuth("admin", "admin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || dialer.List()[0] != want {
			t.Fatalf("toggle status=%d endpoints=%v, want %q", w.Code, dialer.List(), want)
		}
	}
	if err := dialer.Remove("127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
}
