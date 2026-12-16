package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"jarpilot/internal/securefile"
)

// Transfer limits cap how fast files move through this Server, so that a big
// upload or distribution leaves room on the link for pages, commands and the
// business traffic on the same line. Each limit is shared by every transfer
// going that way at the same time; zero means no limit.
//
//   - upload: file uploads arriving at this Server, from browsers, MCP
//     clients and a parent Server forwarding to this one.
//   - send: files this Server sends out: chunks to Agents (directly or
//     through a jump host), the HTTP download older Agents use, and uploads
//     forwarded to child Servers.
//
// The limits live in transfer_limits.json in the data directory. They are not
// in Server backups: a backup with a file that an older Server does not know
// cannot be restored there.

const (
	transferLimitFileName = "transfer_limits.json"
	// minTransferLimit (100 KiB/s) keeps the largest upload (2 GiB) inside
	// the transfer timeouts, which allow about 8 KiB/s up to 12 hours.
	minTransferLimit int64 = 100 << 10
	maxTransferLimit int64 = 10 << 30
	// rateLimitPiece is the most a limited reader or writer moves between
	// waits, so that a limited stream goes out evenly.
	rateLimitPiece = 32 << 10
	// fileChunkMessageOverhead is the message around a file chunk's encoded
	// data on the Agent connection.
	fileChunkMessageOverhead = 128
)

// fileRequestStale is how long a file chunk request may wait here before it
// is dropped unsent. Agents give up on a chunk after 3 minutes and ask again;
// a reply sent later only takes bandwidth from the retry. Tests shorten it.
var fileRequestStale = 150 * time.Second

type transferLimitSettings struct {
	Upload int64 `json:"upload_bytes_per_second"`
	Send   int64 `json:"send_bytes_per_second"`
}

func (s transferLimitSettings) validate() error {
	for _, item := range []struct {
		name  string
		value int64
	}{{"上传到控制端", s.Upload}, {"控制端发出", s.Send}} {
		if item.value != 0 && (item.value < minTransferLimit || item.value > maxTransferLimit) {
			return fmt.Errorf("%s的限速要在 0.1–10240 MB/s 之间，不限速填 0", item.name)
		}
	}
	return nil
}

// rateLimiter is a token bucket shared by the transfers going one way.
// Callers reserve bytes and wait until the bucket has paid for them; a
// reservation can run ahead of the bucket, so the waits queue in order.
type rateLimiter struct {
	mu      sync.Mutex
	rate    float64 // bytes per second; 0 means no limit
	tokens  float64 // negative while reservations are ahead of the rate
	last    time.Time
	changed chan struct{} // closed and replaced when the rate changes
	now     func() time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{changed: make(chan struct{}), now: time.Now}
}

// burst is how much may go at once after a quiet spell: a quarter second.
func (l *rateLimiter) burstLocked() float64 {
	if burst := l.rate / 4; burst > rateLimitPiece {
		return burst
	}
	return rateLimitPiece
}

func (l *rateLimiter) setLimit(bytesPerSecond int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if float64(bytesPerSecond) == l.rate {
		return
	}
	// Waiters reserved at the old rate reserve again at the new one.
	l.rate, l.tokens, l.last = float64(bytesPerSecond), 0, l.now()
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *rateLimiter) limit() int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return int64(l.rate)
}

// reserve takes n bytes from the bucket and says how long the caller must
// wait before sending them.
func (l *rateLimiter) reserve(n int) (time.Duration, chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rate <= 0 || n <= 0 {
		return 0, l.changed
	}
	now := l.now()
	l.tokens += now.Sub(l.last).Seconds() * l.rate
	if burst := l.burstLocked(); l.tokens > burst {
		l.tokens = burst
	}
	l.last = now
	l.tokens -= float64(n)
	if l.tokens >= 0 {
		return 0, l.changed
	}
	return time.Duration(-l.tokens / l.rate * float64(time.Second)), l.changed
}

// refund returns bytes that were reserved but will not be sent, unless the
// rate changed meanwhile (the bucket was reset then).
func (l *rateLimiter) refund(n int, reservedUnder chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.changed == reservedUnder && l.rate > 0 {
		l.tokens += float64(n)
		if burst := l.burstLocked(); l.tokens > burst {
			l.tokens = burst
		}
	}
}

// waitUntil blocks until n bytes may be sent. It returns false, sending
// nothing, when stop closes first or when the bytes could not go before
// deadline (zero means none).
func (l *rateLimiter) waitUntil(stop <-chan struct{}, n int, deadline time.Time) bool {
	if l == nil {
		return true
	}
	for {
		delay, changed := l.reserve(n)
		if delay <= 0 {
			return true
		}
		if !deadline.IsZero() && l.now().Add(delay).After(deadline) {
			l.refund(n, changed)
			return false
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
			return true
		case <-changed:
			timer.Stop()
		case <-stop:
			timer.Stop()
			l.refund(n, changed)
			return false
		}
	}
}

func (l *rateLimiter) wait(stop <-chan struct{}, n int) bool {
	return l.waitUntil(stop, n, time.Time{})
}

// limitedReader paces reads from r to the limiter.
type limitedReader struct {
	r     io.ReadCloser
	limit *rateLimiter
	ctx   context.Context
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if len(p) > rateLimitPiece {
		p = p[:rateLimitPiece]
	}
	n, err := l.r.Read(p)
	if n > 0 && !l.limit.wait(l.ctx.Done(), n) && err == nil {
		err = l.ctx.Err()
	}
	return n, err
}

func (l *limitedReader) Close() error { return l.r.Close() }

// limitedResponseWriter paces a response body to the limiter.
type limitedResponseWriter struct {
	http.ResponseWriter
	limit *rateLimiter
	stop  <-chan struct{}
}

func (w *limitedResponseWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		piece := p
		if len(piece) > rateLimitPiece {
			piece = piece[:rateLimitPiece]
		}
		if !w.limit.wait(w.stop, len(piece)) {
			return written, context.Canceled
		}
		n, err := w.ResponseWriter.Write(piece)
		written += n
		if err != nil {
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}

type transferLimits struct {
	path   string
	mu     sync.Mutex
	saved  transferLimitSettings
	upload *rateLimiter
	send   *rateLimiter
}

func newTransferLimits(dataDir string) *transferLimits {
	t := &transferLimits{path: filepath.Join(dataDir, transferLimitFileName), upload: newRateLimiter(), send: newRateLimiter()}
	data, err := securefile.ReadFile(t.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return t
	case err != nil:
		log.Printf("读取传输限速设置失败，按不限速运行: %v", err)
		return t
	}
	var settings transferLimitSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		log.Printf("传输限速设置 %s 无效，按不限速运行: %v", t.path, err)
		return t
	}
	if err := settings.validate(); err != nil {
		log.Printf("传输限速设置 %s 无效，按不限速运行: %v", t.path, err)
		return t
	}
	t.apply(settings)
	return t
}

func (t *transferLimits) apply(settings transferLimitSettings) {
	t.saved = settings
	t.upload.setLimit(settings.Upload)
	t.send.setLimit(settings.Send)
}

func (t *transferLimits) settings() transferLimitSettings {
	if t == nil {
		return transferLimitSettings{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.saved
}

func (t *transferLimits) save(settings transferLimitSettings) error {
	if err := settings.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := securefile.WriteFile(t.path, data); err != nil {
		return fmt.Errorf("保存传输限速设置失败: %w", err)
	}
	t.apply(settings)
	return nil
}

func (t *transferLimits) uploadLimiter() *rateLimiter {
	if t == nil {
		return nil
	}
	return t.upload
}

func (t *transferLimits) sendLimiter() *rateLimiter {
	if t == nil {
		return nil
	}
	return t.send
}

// limitUpload paces the body of a file upload to the upload limit.
func (a *apiServer) limitUpload(r *http.Request) {
	if limit := a.transfer.uploadLimiter(); limit != nil && r.Body != nil && r.Body != http.NoBody {
		r.Body = &limitedReader{r: r.Body, limit: limit, ctx: r.Context()}
	}
}

// transferRateText is how a limit reads in the operation record.
func transferRateText(bytesPerSecond int64) string {
	if bytesPerSecond <= 0 {
		return "不限速"
	}
	// The page sends MB/s times 1048576, rounded to whole bytes; two decimals
	// give back what was typed.
	return strconv.FormatFloat(math.Round(float64(bytesPerSecond)/(1<<20)*100)/100, 'f', -1, 64) + " MB/s"
}

// GET/PUT /api/server/transfer-limit
func (a *apiServer) handleTransferLimit(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, a.transfer.settings())
	case http.MethodPut:
		if a.principalOf(r).Role != "admin" {
			writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员可修改传输限速"))
			return
		}
		var input transferLimitSettings
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("传输限速参数无效: %v", err))
			return
		}
		if err := input.validate(); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := a.transfer.save(input); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if result := auditResultOf(r); result != nil {
			result.Result = "上传到控制端 " + transferRateText(input.Upload) + "，控制端发出 " + transferRateText(input.Send)
		}
		writeJSON(w, http.StatusOK, a.transfer.settings())
	default:
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET、PUT"))
	}
}
