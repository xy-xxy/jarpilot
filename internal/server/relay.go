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

const (
	relayLegacyWriteChunk = 64 * 1024
	relayLegacyReadChunk  = 128 * 1024
	relayPipelineWindow   = 8
	relayReadAhead        = 4
	relayWriteBuffer      = 4 << 20
	relayCloseFlush       = 10 * time.Second
	relayPollWaitMS       = 20000
)

// relayTunnelConn presents a TCP stream carried over relay RPCs on a jump
// Agent's control channel. Writes are buffered like a socket send buffer and
// drained by a background sender, so small writes (record headers, frames)
// coalesce instead of each costing a full control-channel round trip.
// Agents that report RelayPipeline accept sequenced requests, which lets
// several writes and read polls be in flight at once.
type relayTunnelConn struct {
	hub                         *Hub
	via, id, target             string
	pipeline                    bool
	mu                          sync.Mutex
	changed                     chan struct{}
	closing, closed             bool
	readDeadline, writeDeadline time.Time

	wbuf     []byte
	inflight int
	writeSeq uint64
	writeErr error
	sending  bool

	readMu  sync.Mutex
	readBuf []byte
	readEOF bool
	readErr error
	readSeq uint64
	polls   []*relayPoll
	// readWindow is how many sequenced polls to keep in flight: 1 while the
	// stream is idle or trickling (a single long poll), relayReadAhead while
	// full chunks show a backlog. Stacking long polls on an idle stream would
	// make the Agent run them back to back and time the last one out.
	readWindow int
}

type relayPoll struct {
	done   chan struct{}
	result proto.RelayReadResult
	err    error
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
	h.mu.Lock()
	if e := h.nodes[via]; e != nil {
		c.pipeline = e.info.RelayPipeline
	}
	h.mu.Unlock()
	openTimeout := 15 * time.Second
	if strings.HasPrefix(service, "@db:") {
		openTimeout = 30 * time.Second
	}
	if _, err := c.call(proto.ActionRelayOpen, proto.RelayPayload{ID: c.id, Address: target, Service: service}, openTimeout); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *relayTunnelConn) call(action string, p proto.RelayPayload, timeout time.Duration) (json.RawMessage, error) {
	return c.hub.CallT(c.via, action, "", p, timeout)
}

// notifyLocked wakes every goroutine waiting on a state change.
func (c *relayTunnelConn) notifyLocked() {
	if c.changed != nil {
		close(c.changed)
	}
	c.changed = make(chan struct{})
}

func (c *relayTunnelConn) changedLocked() chan struct{} {
	if c.changed == nil {
		c.changed = make(chan struct{})
	}
	return c.changed
}

// waitChange reports false when the deadline passes before ch is closed.
func waitChange(ch <-chan struct{}, deadline time.Time) bool {
	if deadline.IsZero() {
		<-ch
		return true
	}
	wait := time.Until(deadline)
	if wait <= 0 {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

func (c *relayTunnelConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for {
		c.mu.Lock()
		closed := c.closed || c.closing
		deadline := c.readDeadline
		changed := c.changedLocked()
		c.mu.Unlock()
		if closed {
			return 0, net.ErrClosed
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return 0, timeoutError{}
		}
		if len(c.readBuf) > 0 {
			n := copy(b, c.readBuf)
			c.readBuf = c.readBuf[n:]
			return n, nil
		}
		if c.readEOF {
			return 0, io.EOF
		}
		if c.readErr != nil {
			return 0, c.readErr
		}
		if !c.pipeline {
			if err := c.pollLegacy(deadline); err != nil {
				return 0, err
			}
			continue
		}
		if c.readWindow < 1 {
			c.readWindow = 1
		}
		for len(c.polls) < c.readWindow {
			c.startPoll()
		}
		head := c.polls[0]
		var timer *time.Timer
		var expired <-chan time.Time
		if !deadline.IsZero() {
			timer = time.NewTimer(time.Until(deadline))
			expired = timer.C
		}
		timedOut := false
		select {
		case <-head.done:
			c.polls = c.polls[1:]
			if head.err != nil {
				c.readErr = head.err
				c.polls = nil
			} else {
				c.readBuf = head.result.Data
				if len(head.result.Data) >= proto.RelayPipelineChunk {
					c.readWindow = relayReadAhead
				} else {
					c.readWindow = 1
				}
				if head.result.EOF {
					c.readEOF = true
					c.polls = nil
				}
			}
		case <-changed:
		case <-expired:
			timedOut = true
		}
		if timer != nil {
			timer.Stop()
		}
		if timedOut {
			return 0, timeoutError{}
		}
	}
}

// pollLegacy performs one blocking read RPC for Agents without sequencing.
func (c *relayTunnelConn) pollLegacy(deadline time.Time) error {
	wait := relayPollWaitMS
	if !deadline.IsZero() {
		left := time.Until(deadline)
		if left <= 0 {
			return timeoutError{}
		}
		if left < relayPollWaitMS*time.Millisecond {
			wait = int(left / time.Millisecond)
			if wait < 1 {
				wait = 1
			}
		}
	}
	// Agent may wait up to 20s for data. Leave room for control-channel
	// latency and jump relays before declaring the TCP stream dead.
	data, err := c.call(proto.ActionRelayRead, proto.RelayPayload{ID: c.id, Max: relayLegacyReadChunk, WaitMS: wait}, time.Duration(wait)*time.Millisecond+40*time.Second)
	if err != nil {
		return err
	}
	var result proto.RelayReadResult
	if err := json.Unmarshal(data, &result); err != nil {
		return err
	}
	c.readBuf = result.Data
	c.readEOF = result.EOF
	return nil
}

func (c *relayTunnelConn) startPoll() {
	c.readSeq++
	seq := c.readSeq
	poll := &relayPoll{done: make(chan struct{})}
	c.polls = append(c.polls, poll)
	go func() {
		defer close(poll.done)
		data, err := c.call(proto.ActionRelayRead, proto.RelayPayload{ID: c.id, Max: proto.RelayPipelineChunk, WaitMS: relayPollWaitMS, Seq: seq}, relayPollWaitMS*time.Millisecond+40*time.Second)
		if err == nil {
			err = json.Unmarshal(data, &poll.result)
		}
		poll.err = err
	}()
}

func (c *relayTunnelConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for n < len(b) {
		if c.closed || c.closing {
			return n, net.ErrClosed
		}
		if c.writeErr != nil {
			return n, c.writeErr
		}
		deadline := c.writeDeadline
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return n, timeoutError{}
		}
		space := relayWriteBuffer - len(c.wbuf)
		if space <= 0 {
			changed := c.changedLocked()
			c.mu.Unlock()
			waitChange(changed, deadline)
			c.mu.Lock()
			continue
		}
		take := len(b) - n
		if take > space {
			take = space
		}
		c.wbuf = append(c.wbuf, b[n:n+take]...)
		n += take
		if !c.sending {
			c.sending = true
			go c.sendLoop()
		}
		c.notifyLocked()
	}
	return n, nil
}

// sendLoop drains the write buffer in order and exits once it is empty.
func (c *relayTunnelConn) sendLoop() {
	chunkSize, window := relayLegacyWriteChunk, 1
	if c.pipeline {
		chunkSize, window = proto.RelayPipelineChunk, relayPipelineWindow
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		if c.writeErr != nil || c.closed || len(c.wbuf) == 0 {
			if c.writeErr != nil || c.closed {
				c.wbuf = nil
			}
			c.sending = false
			c.notifyLocked()
			return
		}
		if c.inflight >= window {
			changed := c.changedLocked()
			c.mu.Unlock()
			<-changed
			c.mu.Lock()
			continue
		}
		size := len(c.wbuf)
		if size > chunkSize {
			size = chunkSize
		}
		chunk := append([]byte(nil), c.wbuf[:size]...)
		if size == len(c.wbuf) {
			c.wbuf = nil
		} else {
			c.wbuf = c.wbuf[size:]
		}
		var seq uint64
		if c.pipeline {
			c.writeSeq++
			seq = c.writeSeq
		}
		c.inflight++
		c.notifyLocked()
		if window == 1 {
			c.mu.Unlock()
			err := c.sendChunk(seq, chunk)
			c.mu.Lock()
			c.finishChunkLocked(err)
			continue
		}
		go func() {
			err := c.sendChunk(seq, chunk)
			c.mu.Lock()
			c.finishChunkLocked(err)
			c.mu.Unlock()
		}()
	}
}

func (c *relayTunnelConn) sendChunk(seq uint64, data []byte) error {
	_, err := c.call(proto.ActionRelayWrite, proto.RelayPayload{ID: c.id, Data: data, Seq: seq}, 2*time.Minute)
	return err
}

func (c *relayTunnelConn) finishChunkLocked(err error) {
	c.inflight--
	if err != nil && c.writeErr == nil {
		c.writeErr = err
	}
	c.notifyLocked()
}

// Close returns at once; like a TCP close, buffered writes are flushed in
// the background (bounded by relayCloseFlush) before the relay is released.
func (c *relayTunnelConn) Close() error {
	c.mu.Lock()
	if c.closed || c.closing {
		c.mu.Unlock()
		return nil
	}
	c.closing = true
	c.notifyLocked()
	pending := c.writeErr == nil && (len(c.wbuf) > 0 || c.inflight > 0)
	c.mu.Unlock()
	if !pending {
		return c.finishClose()
	}
	go func() { _ = c.finishClose() }()
	return nil
}

func (c *relayTunnelConn) finishClose() error {
	deadline := time.Now().Add(relayCloseFlush)
	c.mu.Lock()
	for c.writeErr == nil && (len(c.wbuf) > 0 || c.inflight > 0) {
		changed := c.changedLocked()
		c.mu.Unlock()
		ok := waitChange(changed, deadline)
		c.mu.Lock()
		if !ok {
			break
		}
	}
	c.closed = true
	c.wbuf = nil
	c.notifyLocked()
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
	c.notifyLocked()
	c.mu.Unlock()
	return nil
}
func (c *relayTunnelConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.notifyLocked()
	c.mu.Unlock()
	return nil
}
func (c *relayTunnelConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.notifyLocked()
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
