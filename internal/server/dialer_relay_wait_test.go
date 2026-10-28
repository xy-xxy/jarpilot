package server

import (
	"crypto/tls"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestRelayDialWaitsForJumpAndWakesOnReconnect(t *testing.T) {
	for _, prefix := range []string{"", "legacy://", "tls://", "legacy://tls://"} {
		t.Run(prefix, func(t *testing.T) {
			h := NewHub("shared-token", filepath.Join(t.TempDir(), "nodes.json"))
			d := &Dialer{hub: h, token: "shared-token", tlsConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() { d.dialLoop(prefix+"via://jump/192.0.2.5:7720", stop); close(done) }()
			defer func() {
				close(stop)
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("relay dialer did not stop")
				}
			}()

			// No relay request can be attempted while jump is absent.
			time.Sleep(50 * time.Millisecond)
			if got := atomic.LoadUint64(&h.seq); got != 0 {
				t.Fatalf("dialed while jump was offline: %d requests", got)
			}

			attempts := make(chan struct{}, 2)
			connect := func() func() {
				conn := &agentConn{pending: make(map[string]chan *proto.Message), closeFn: func() {}}
				conn.writeFn = func(m *proto.Message) error {
					if m.Action != proto.ActionRelayOpen {
						return errors.New("unexpected relay action")
					}
					attempts <- struct{}{}
					return errors.New("test relay refused")
				}
				return h.registerConn(proto.NodeInfo{ID: "jump", Name: "jump"}, conn, "192.0.2.1")
			}
			cleanup := connect()
			select {
			case <-attempts:
			case <-time.After(time.Second):
				t.Fatal("did not dial after jump came online")
			}
			cleanup()
			// A reconnect must wake the backoff immediately, not after 3 seconds.
			cleanup = connect()
			select {
			case <-attempts:
			case <-time.After(time.Second):
				t.Fatal("did not dial immediately after jump reconnected")
			}
			cleanup()
		})
	}
}

func TestWaitRelayOnlineCanBeStoppedOffline(t *testing.T) {
	h := NewHub("token", filepath.Join(t.TempDir(), "nodes.json"))
	d := &Dialer{hub: h}
	stop := make(chan struct{})
	done := make(chan bool, 1)
	go func() { done <- d.waitRelayOnline("jump", stop) }()
	close(stop)
	select {
	case online := <-done:
		if online {
			t.Fatal("reported offline jump online")
		}
	case <-time.After(time.Second):
		t.Fatal("wait ignored stop")
	}
}
