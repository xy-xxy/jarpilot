package agent

import (
	"log"
	"net"
	"sync"
	"time"
)

const (
	maxControlHandshakes      = 128
	maxControlHandshakesPerIP = 3
	maxControlFailurePeers    = 4096
)

type controlPeerState struct {
	active      int
	failures    int
	windowStart time.Time
	bannedUntil time.Time
	lastSeen    time.Time
}

type controlHandshakeGate struct {
	mu         sync.Mutex
	peers      map[string]*controlPeerState
	active     int
	logWindow  time.Time
	logged     int
	suppressed int
}

func (c *Connector) handshakeGate() *controlHandshakeGate {
	c.controlGateMu.Lock()
	defer c.controlGateMu.Unlock()
	if c.controlGate == nil {
		c.controlGate = &controlHandshakeGate{peers: make(map[string]*controlPeerState)}
	}
	return c.controlGate
}

func controlRemoteIP(remote net.Addr) string {
	host, _, err := net.SplitHostPort(remote.String())
	if err != nil {
		return remote.String()
	}
	return host
}

func (g *controlHandshakeGate) admit(ip string, now time.Time) (func(), bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active >= maxControlHandshakes {
		return nil, false
	}
	peer := g.peers[ip]
	if peer == nil {
		if len(g.peers) >= maxControlFailurePeers {
			for oldIP, old := range g.peers {
				if old.active == 0 {
					delete(g.peers, oldIP)
					break
				}
			}
			if len(g.peers) >= maxControlFailurePeers {
				return nil, false
			}
		}
		peer = &controlPeerState{windowStart: now}
		g.peers[ip] = peer
	}
	peer.lastSeen = now
	if peer.bannedUntil.After(now) || peer.active >= maxControlHandshakesPerIP {
		return nil, false
	}
	if now.Sub(peer.windowStart) > time.Minute {
		peer.windowStart, peer.failures = now, 0
	}
	peer.active++
	g.active++
	return func() {
		g.mu.Lock()
		peer.active--
		g.active--
		g.mu.Unlock()
	}, true
}

func (g *controlHandshakeGate) failed(ip string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	peer := g.peers[ip]
	if peer == nil {
		return
	}
	if now.Sub(peer.windowStart) > time.Minute {
		peer.windowStart, peer.failures = now, 0
	}
	peer.failures++
	peer.lastSeen = now
	if peer.failures >= 6 {
		peer.bannedUntil = now.Add(10 * time.Minute)
		peer.failures = 0
	}
}

func (g *controlHandshakeGate) succeeded(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if peer := g.peers[ip]; peer != nil {
		peer.failures = 0
		peer.bannedUntil = time.Time{}
	}
}

// Log at most 20 invalid handshakes per minute across all peers.
func (g *controlHandshakeGate) logFailure(remote string, err error) {
	now := time.Now()
	g.mu.Lock()
	if g.logWindow.IsZero() || now.Sub(g.logWindow) >= time.Minute {
		if g.suppressed > 0 {
			log.Printf("控制连接认证失败日志已合并 %d 条", g.suppressed)
		}
		g.logWindow, g.logged, g.suppressed = now, 0, 0
	}
	show := g.logged < 20
	if show {
		g.logged++
	} else {
		g.suppressed++
	}
	g.mu.Unlock()
	if show {
		log.Printf("控制连接认证失败，来自 %s: %v", remote, err)
	}
}
