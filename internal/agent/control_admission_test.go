package agent

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func TestControlHandshakeGateTemporarilyBansRepeatedFailures(t *testing.T) {
	g := &controlHandshakeGate{peers: make(map[string]*controlPeerState)}
	now := time.Unix(1000, 0)
	for i := 0; i < 6; i++ {
		release, ok := g.admit("192.0.2.1", now.Add(time.Duration(i)*time.Second))
		if !ok {
			t.Fatalf("attempt %d rejected before threshold", i)
		}
		g.failed("192.0.2.1", now.Add(time.Duration(i)*time.Second))
		release()
	}
	if _, ok := g.admit("192.0.2.1", now.Add(time.Minute)); ok {
		t.Fatal("repeated failures were not banned")
	}
	if release, ok := g.admit("192.0.2.2", now.Add(time.Minute)); !ok {
		t.Fatal("other IP was banned")
	} else {
		release()
	}
	release, ok := g.admit("192.0.2.1", now.Add(10*time.Minute+6*time.Second))
	if !ok {
		t.Fatal("temporary ban did not expire")
	}
	g.succeeded("192.0.2.1")
	release()
	if next, ok := g.admit("192.0.2.1", now.Add(10*time.Minute+7*time.Second)); !ok {
		t.Fatal("success did not restore access")
	} else {
		next()
	}
}

func TestControlHandshakeGateLimitsConcurrentConnectionsAndMemory(t *testing.T) {
	g := &controlHandshakeGate{peers: make(map[string]*controlPeerState)}
	now := time.Unix(1000, 0)
	var release []func()
	for i := 0; i < maxControlHandshakesPerIP; i++ {
		done, ok := g.admit("192.0.2.1", now)
		if !ok {
			t.Fatal("valid per-IP slot refused")
		}
		release = append(release, done)
	}
	if _, ok := g.admit("192.0.2.1", now); ok {
		t.Fatal("per-IP handshake limit ignored")
	}
	for _, done := range release {
		done()
	}
	release = nil
	for i := 0; i < maxControlHandshakes; i++ {
		done, ok := g.admit(fmt.Sprintf("192.0.2.%d", i), now)
		if !ok {
			t.Fatal("global slots exhausted early")
		}
		release = append(release, done)
	}
	if _, ok := g.admit("198.51.100.1", now); ok {
		t.Fatal("global handshake limit ignored")
	}
	for _, done := range release {
		done()
	}
	for i := 0; i < maxControlFailurePeers+50; i++ {
		done, ok := g.admit(fmt.Sprintf("2001:db8::%x", i), now)
		if !ok {
			t.Fatal("peer table blocked fresh IP")
		}
		done()
	}
	if len(g.peers) > maxControlFailurePeers {
		t.Fatalf("unbounded peer table: %d", len(g.peers))
	}
	if ip := controlRemoteIP(&net.TCPAddr{IP: net.ParseIP("203.0.113.5"), Port: 1234}); ip != "203.0.113.5" {
		t.Fatalf("remote IP %q", ip)
	}
}

func TestControlHandshakeGateCombinesExcessFailureLogs(t *testing.T) {
	g := &controlHandshakeGate{peers: make(map[string]*controlPeerState)}
	for i := 0; i < 25; i++ {
		g.logFailure("192.0.2.1:1234", fmt.Errorf("invalid handshake"))
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.logged != 20 || g.suppressed != 5 {
		t.Fatalf("logged %d, suppressed %d", g.logged, g.suppressed)
	}
}
