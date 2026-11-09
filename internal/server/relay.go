package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

type relayEndpoint struct{ via, target string }

func parseRelayEndpoint(ep string) (relayEndpoint, bool) {
	const prefix = "via://"
	if len(ep) < len(prefix) || ep[:len(prefix)] != prefix {
		return relayEndpoint{}, false
	}
	rest := ep[len(prefix):]
	i := -1
	for n := range rest {
		if rest[n] == '/' {
			i = n
			break
		}
	}
	if i <= 0 || i == len(rest)-1 {
		return relayEndpoint{}, true
	}
	return relayEndpoint{via: rest[:i], target: rest[i+1:]}, true
}

func normalizeDialEndpoint(ep string) string {
	ep = trimSpace(ep)
	if target, legacy := splitLegacyEndpoint(ep); legacy {
		if target == "" || strings.HasPrefix(target, "legacy://") {
			return ""
		}
		plain, _ := splitTLSEndpoint(target)
		if relay, ok := parseRelayEndpoint(plain); ok {
			plain = relay.target
		}
		if _, _, web := controlWebTarget(plain, false); web {
			return ""
		}
		normal := normalizeDialEndpoint(target)
		if normal == "" {
			return ""
		}
		return "legacy://" + normal
	}
	if target, encrypted := splitTLSEndpoint(ep); encrypted {
		if target == "" || strings.HasPrefix(target, "tls://") || strings.HasPrefix(target, "legacy://") {
			return ""
		}
		normal := normalizeDialEndpoint(target)
		if normal == "" {
			return ""
		}
		return "tls://" + normal
	}
	if r, isRelay := parseRelayEndpoint(ep); isRelay {
		if r.via == "" || r.target == "" {
			return ""
		}
		if _, _, web := controlWebTarget(r.target, false); web {
			return "via://" + r.via + "/" + r.target
		}
		if normalizeEndpoint(r.target) == "" {
			return ""
		}
		return "via://" + r.via + "/" + r.target
	}
	if _, _, web := controlWebTarget(ep, false); web {
		return ep
	}
	return normalizeEndpoint(ep)
}

// controlWebTarget recognizes host:port/prefix and ws(s)://host:port/prefix.
// A bare host:port remains the original raw-TCP control protocol.
func controlWebTarget(target string, tlsEnabled bool) (webURL, address string, ok bool) {
	explicit := strings.HasPrefix(target, "ws://") || strings.HasPrefix(target, "wss://")
	if !explicit && !strings.Contains(target, "/") {
		return "", "", false
	}
	raw := target
	if !explicit {
		raw = "ws://" + target
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" || u.Path == "" || strings.Contains(target, "%") {
		return "", "", false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return "", "", false
	}
	for _, part := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if part == "" || part == "." || part == ".." || strings.IndexFunc(part, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
		}) >= 0 {
			return "", "", false
		}
	}
	address = u.Host
	if tlsEnabled || u.Scheme == "wss" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/ws/control") {
		u.Path += "/ws/control"
	}
	return u.String(), address, true
}

func splitLegacyEndpoint(ep string) (string, bool) {
	if strings.HasPrefix(ep, "legacy://") {
		return strings.TrimPrefix(ep, "legacy://"), true
	}
	return ep, false
}

func splitTLSEndpoint(ep string) (string, bool) {
	if strings.HasPrefix(ep, "tls://") {
		return strings.TrimPrefix(ep, "tls://"), true
	}
	return ep, false
}

type relayTunnelConn struct {
	hub                         *Hub
	via, id, target             string
	mu                          sync.Mutex
	readMu                      sync.Mutex
	closed                      bool
	readDeadline, writeDeadline time.Time
}

func newRelayTunnelConn(h *Hub, via, target string) (*relayTunnelConn, error) {
	return openRelayTunnelConn(h, via, target, "")
}

func newServiceConsoleConn(h *Hub, nodeID, service string) (*relayTunnelConn, error) {
	return openRelayTunnelConn(h, nodeID, "", service)
}

func newDatabaseProxyConn(h *Hub, nodeID, name string) (*relayTunnelConn, error) {
	return openRelayTunnelConn(h, nodeID, "", "@db:"+name)
}

func openRelayTunnelConn(h *Hub, via, target, service string) (*relayTunnelConn, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	c := &relayTunnelConn{hub: h, via: via, target: target, id: hex.EncodeToString(b[:])}
	if _, err := c.call(proto.ActionRelayOpen, proto.RelayPayload{ID: c.id, Address: target, Service: service}, 15*time.Second); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *relayTunnelConn) call(action string, p proto.RelayPayload, timeout time.Duration) (json.RawMessage, error) {
	return c.hub.CallT(c.via, action, "", p, timeout)
}

func (c *relayTunnelConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return 0, net.ErrClosed
		}
		deadline := c.readDeadline
		c.mu.Unlock()
		wait := 20000
		if !deadline.IsZero() {
			left := time.Until(deadline)
			if left <= 0 {
				return 0, timeoutError{}
			}
			if left < 20*time.Second {
				wait = int(left / time.Millisecond)
				if wait < 1 {
					wait = 1
				}
			}
		}
		max := len(b)
		if max > 32*1024 {
			max = 32 * 1024
		}
		data, err := c.call(proto.ActionRelayRead, proto.RelayPayload{ID: c.id, Max: max, WaitMS: wait}, 25*time.Second)
		if err != nil {
			return 0, err
		}
		var result proto.RelayReadResult
		if err := json.Unmarshal(data, &result); err != nil {
			return 0, err
		}
		n := copy(b, result.Data)
		if n > 0 {
			return n, nil
		}
		if result.EOF {
			return 0, io.EOF
		}
	}
}

func (c *relayTunnelConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	closed, deadline := c.closed, c.writeDeadline
	c.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return 0, timeoutError{}
	}
	n := 0
	for n < len(b) {
		end := n + 64*1024
		if end > len(b) {
			end = len(b)
		}
		if _, err := c.call(proto.ActionRelayWrite, proto.RelayPayload{ID: c.id, Data: b[n:end]}, 2*time.Minute); err != nil {
			return n, err
		}
		n = end
	}
	return n, nil
}

func (c *relayTunnelConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	_, err := c.call(proto.ActionRelayClose, proto.RelayPayload{ID: c.id}, 5*time.Second)
	return err
}
func (c *relayTunnelConn) LocalAddr() net.Addr  { return relayAddr("127.0.0.1:0") }
func (c *relayTunnelConn) RemoteAddr() net.Addr { return relayAddr(c.target) }
func (c *relayTunnelConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}
func (c *relayTunnelConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	return nil
}
func (c *relayTunnelConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}

type relayAddr string

func (a relayAddr) Network() string { return "tcp" }
func (a relayAddr) String() string  { return string(a) }

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

var _ net.Conn = (*relayTunnelConn)(nil)
