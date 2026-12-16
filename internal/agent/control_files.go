package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

type fileDownloader func(fileID, dst, wantSHA string, size int64, transferID string) error

var errFileChunkTimeout = errors.New("等待文件分块超时")

// downloadPayload never falls back to HTTP when an operation authorizes an in-session transfer.
func (c *Connector) downloadPayload(fileID, dst, wantSHA string, size int64, transferID, baseURL string, downloaders ...fileDownloader) error {
	if transferID != "" {
		if len(downloaders) == 0 || downloaders[0] == nil {
			return fmt.Errorf("当前连接不支持控制通道文件传输")
		}
		return downloaders[0](fileID, dst, wantSHA, size, transferID)
	}
	return c.downloadFileWithTimeout(fileID, dst, wantSHA, proto.FileTransferTimeout(size), baseURL)
}

// Each TCP session owns a separate client, including when reverse and forward connections coexist.
type controlFileClient struct {
	send         func(*proto.Message) error
	sendMu       sync.Mutex
	mu           sync.Mutex
	seq          uint64
	pending      map[string]chan *proto.Message
	done         chan struct{}
	closed       bool
	chunkTimeout time.Duration
}

func newControlFileClient(send func(*proto.Message) error) *controlFileClient {
	return &controlFileClient{send: send, pending: make(map[string]chan *proto.Message), done: make(chan struct{}),
		chunkTimeout: 3 * time.Minute}
}

func (f *controlFileClient) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		f.pending = make(map[string]chan *proto.Message)
		close(f.done)
	}
}

func (f *controlFileClient) deliver(msg *proto.Message) {
	f.mu.Lock()
	ch := f.pending[msg.ID]
	delete(f.pending, msg.ID)
	f.mu.Unlock()
	if ch != nil {
		// Buffered channels are never closed: duplicate/late replies cannot block or panic.
		ch <- msg
	}
}

func (f *controlFileClient) request(ctx context.Context, p proto.FileChunkRequest) (*proto.Message, error) {
	return f.requestWithTimeout(ctx, p, f.chunkTimeout)
}

func (f *controlFileClient) requestWithTimeout(ctx context.Context, p proto.FileChunkRequest, chunkTimeout time.Duration) (*proto.Message, error) {
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil, fmt.Errorf("文件传输连接已断开")
	}
	f.seq++
	id := fmt.Sprintf("file-%d", f.seq)
	ch := make(chan *proto.Message, 1)
	f.pending[id] = ch
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.pending, id)
		f.mu.Unlock()
	}()
	timer := time.NewTimer(chunkTimeout)
	defer timer.Stop()
	f.sendMu.Lock()
	sendErr := f.send(&proto.Message{Type: proto.TypeFileRequest, ID: id, Payload: payload})
	f.sendMu.Unlock()
	if sendErr != nil {
		return nil, fmt.Errorf("发送文件分块请求失败: %w", sendErr)
	}
	select {
	case <-f.done:
		return nil, fmt.Errorf("文件传输连接已断开")
	case <-ctx.Done():
		return nil, fmt.Errorf("文件传输超时: %w", context.Cause(ctx))
	case <-timer.C:
		return nil, errFileChunkTimeout
	case msg := <-ch:
		return msg, nil
	}
}

// transferClock ends a transfer that has been active for longer than limit.
// The time the Server holds it back (a paused distribution) does not count.
type transferClock struct {
	mu       sync.Mutex
	started  time.Time
	pausedAt time.Time // zero while chunks come in
	paused   time.Duration
}

// newTransferClock returns the context of a transfer, which ends with
// context.DeadlineExceeded as its cause when the time is up.
func newTransferClock(limit time.Duration) (*transferClock, context.Context, context.CancelFunc) {
	clock := &transferClock{started: time.Now()}
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			remaining := limit - clock.active()
			if remaining <= 0 {
				cancel(context.DeadlineExceeded)
				return
			}
			// While paused this does not shrink; look again at a calm pace.
			if remaining < 20*time.Millisecond {
				remaining = 20 * time.Millisecond
			}
			timer.Reset(remaining)
		}
	}()
	return clock, ctx, func() { cancel(nil) }
}

func (c *transferClock) active() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	active := now.Sub(c.started) - c.paused
	if !c.pausedAt.IsZero() {
		active -= now.Sub(c.pausedAt)
	}
	return active
}

func (c *transferClock) pause() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pausedAt.IsZero() {
		c.pausedAt = time.Now()
	}
}

// resume reports whether this ended a pause.
func (c *transferClock) resume() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pausedAt.IsZero() {
		return false
	}
	c.paused += time.Since(c.pausedAt)
	c.pausedAt = time.Time{}
	return true
}

// pausedRetryDelay is how long to wait before asking again for a chunk held
// back by a paused distribution.
func pausedRetryDelay(ms int) time.Duration {
	switch {
	case ms <= 0:
		ms = 500
	case ms < 100:
		ms = 100
	case ms > 2000:
		ms = 2000
	}
	return time.Duration(ms) * time.Millisecond
}

// chunkTransfer is one file being fetched in chunks.
type chunkTransfer struct {
	files              *controlFileClient
	transferID, fileID string
	size, chunkSize    int64
	chunkTimeout       time.Duration
	retries            int
	clock              *transferClock
	tuner              *transferTuner // nil: one request at a time
}

// fetch returns the checked data of the chunk at offset, and how long the
// Server took to answer. A request that times out is sent again, up to
// retries times. While the distribution is paused the Server answers without
// data: that is no failure and says nothing about the link, so the same chunk
// is simply asked for again a little later, for as long as it takes.
func (t *chunkTransfer) fetch(ctx context.Context, offset int64) ([]byte, time.Duration, error) {
	expected := t.chunkSize
	if remaining := t.size - offset; remaining < expected {
		expected = remaining
	}
	timeouts := 0
	for {
		request := proto.FileChunkRequest{TransferID: t.transferID, FileID: t.fileID, Offset: offset, Concurrency: 1}
		if t.tuner != nil {
			request.Concurrency, request.ConcurrencyEpoch = t.tuner.snapshot()
		}
		sent := time.Now()
		msg, err := t.files.requestWithTimeout(ctx, request, t.chunkTimeout)
		latency := time.Since(sent)
		if err != nil {
			if timeouts >= t.retries || !errors.Is(err, errFileChunkTimeout) {
				return nil, 0, err
			}
			timeouts++
			if t.tuner != nil {
				t.tuner.retry()
			}
			continue
		}
		if !msg.OK {
			return nil, 0, fmt.Errorf("控制端文件传输失败: %s", msg.Error)
		}
		var chunk proto.FileChunk
		if err := json.Unmarshal(msg.Data, &chunk); err != nil {
			return nil, 0, err
		}
		if chunk.TransferID != t.transferID || chunk.FileID != t.fileID || chunk.Offset != offset {
			return nil, 0, fmt.Errorf("文件分块大小、标识或偏移不匹配")
		}
		if chunk.Paused {
			timeouts = 0 // the link works; a long pause must not use up the retries
			t.clock.pause()
			timer := time.NewTimer(pausedRetryDelay(chunk.RetryAfterMS))
			select {
			case <-timer.C:
				continue
			case <-ctx.Done():
				timer.Stop()
				return nil, 0, fmt.Errorf("文件传输超时: %w", context.Cause(ctx))
			case <-t.files.done:
				timer.Stop()
				return nil, 0, fmt.Errorf("文件传输连接已断开")
			}
		}
		if int64(len(chunk.Data)) != expected || chunk.EOF != (offset+expected == t.size) {
			return nil, 0, fmt.Errorf("文件分块大小、标识或偏移不匹配")
		}
		if t.clock.resume() && t.tuner != nil {
			t.tuner.resume()
		}
		return chunk.Data, latency, nil
	}
}

func writeChunk(out *os.File, data []byte, offset int64) error {
	if len(data) == 0 {
		return nil
	}
	n, err := out.WriteAt(data, offset)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

func (f *controlFileClient) download(fileID, dst, wantSHA string, size int64, transferID string) (err error) {
	return f.downloadWithTimeout(fileID, dst, wantSHA, size, transferID, proto.FileTransferTimeout(size), f.chunkTimeout, 2)
}

func (f *controlFileClient) downloadUpgrade(fileID, dst, wantSHA string, size int64, transferID string) error {
	return f.downloadParallelWithTimeout(fileID, dst, wantSHA, size, transferID, proto.FileTransferTimeout(size), 3*time.Minute, 2, proto.AgentUpgradeChunkSize)
}

func (f *controlFileClient) downloadJar(fileID, dst, wantSHA string, size int64, transferID string) error {
	return f.downloadWithTimeout(fileID, dst, wantSHA, size, transferID, proto.FileTransferTimeout(size), 3*time.Minute, 2)
}

func (f *controlFileClient) downloadWithTimeout(fileID, dst, wantSHA string, size int64, transferID string, totalTimeout, chunkTimeout time.Duration, retries int) (err error) {
	return f.downloadParallelWithTimeout(fileID, dst, wantSHA, size, transferID, totalTimeout, chunkTimeout, retries, proto.FileChunkSize)
}

func (f *controlFileClient) downloadParallelWithTimeout(fileID, dst, wantSHA string, size int64, transferID string, totalTimeout, chunkTimeout time.Duration, retries int, chunkSize int64) (err error) {
	if transferID == "" || !downloadFileIDRe.MatchString(fileID) {
		return fmt.Errorf("非法控制通道文件传输标识")
	}
	if size < 0 || size > proto.MaxFileSize {
		return fmt.Errorf("文件大小超出限制")
	}
	want, decodeErr := hex.DecodeString(wantSHA)
	if decodeErr != nil || len(want) != sha256.Size {
		return fmt.Errorf("非法文件 SHA256")
	}
	clock, ctx, cancel := newTransferClock(totalTimeout)
	defer cancel()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := out.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	if err := out.Truncate(size); err != nil {
		return err
	}
	count := (size + chunkSize - 1) / chunkSize
	if count == 0 {
		count = 1
	}
	tuner := newTransferTuner(count)
	transfer := &chunkTransfer{files: f, transferID: transferID, fileID: fileID, size: size, chunkSize: chunkSize,
		chunkTimeout: chunkTimeout, retries: retries, clock: clock, tuner: tuner}
	workers := int64(tuner.maximum)
	jobs := make(chan int64)
	producerDone := make(chan struct{})
	failures := make(chan error, 1)
	var wg sync.WaitGroup
	for i := int64(0); i < workers; i++ {
		wg.Add(1)
		go func(worker int64) {
			defer wg.Done()
			for {
				desired, _ := tuner.snapshot()
				if worker >= int64(desired) {
					select {
					case <-producerDone:
						return
					case <-ctx.Done():
						return
					case <-time.After(50 * time.Millisecond):
						continue
					}
				}
				var offset int64
				select {
				case next, ok := <-jobs:
					if !ok {
						return
					}
					offset = next
				case <-ctx.Done():
					return
				}
				data, latency, requestErr := transfer.fetch(ctx, offset)
				if requestErr == nil {
					requestErr = writeChunk(out, data, offset)
				}
				if requestErr == nil {
					tuner.success(int64(len(data)), latency)
				}
				if requestErr != nil {
					select {
					case failures <- requestErr:
					default:
					}
					cancel()
					return
				}
			}
		}(i)
	}
sendJobs:
	for index := int64(0); index < count; index++ {
		select {
		case jobs <- index * chunkSize:
		case <-ctx.Done():
			break sendJobs
		case <-f.done:
			cancel()
			break sendJobs
		}
	}
	close(jobs)
	close(producerDone)
	wg.Wait()
	select {
	case failure := <-failures:
		return failure
	default:
	}
	if ctx.Err() != nil {
		return fmt.Errorf("文件传输超时或连接断开: %w", context.Cause(ctx))
	}
	in, err := os.Open(dst)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(h, in)
	closeErr := in.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if !bytes.Equal(h.Sum(nil), want) {
		return fmt.Errorf("文件 SHA256 校验失败")
	}
	return nil
}
