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
		return nil, fmt.Errorf("文件传输超时: %w", ctx.Err())
	case <-timer.C:
		return nil, errFileChunkTimeout
	case msg := <-ch:
		return msg, nil
	}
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
	ctx, cancel := context.WithTimeout(context.Background(), totalTimeout)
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
				var msg *proto.Message
				var requestErr error
				var latency time.Duration
				for attempt := 0; ; attempt++ {
					desired, epoch := tuner.snapshot()
					sent := time.Now()
					msg, requestErr = f.requestWithTimeout(ctx, proto.FileChunkRequest{TransferID: transferID, FileID: fileID, Offset: offset, Concurrency: desired, ConcurrencyEpoch: epoch}, chunkTimeout)
					latency = time.Since(sent)
					if requestErr == nil || attempt >= retries || !errors.Is(requestErr, errFileChunkTimeout) {
						break
					}
					tuner.retry()
				}
				if requestErr == nil {
					if !msg.OK {
						requestErr = fmt.Errorf("控制端文件传输失败: %s", msg.Error)
					}
				}
				var chunk proto.FileChunk
				if requestErr == nil {
					requestErr = json.Unmarshal(msg.Data, &chunk)
				}
				if requestErr == nil {
					expected := chunkSize
					if remaining := size - offset; remaining < expected {
						expected = remaining
					}
					if chunk.TransferID != transferID || chunk.FileID != fileID || chunk.Offset != offset || int64(len(chunk.Data)) != expected || chunk.EOF != (offset+expected == size) {
						requestErr = fmt.Errorf("文件分块大小、标识或偏移不匹配")
					} else if expected > 0 {
						var n int
						n, requestErr = out.WriteAt(chunk.Data, offset)
						if requestErr == nil && int64(n) != expected {
							requestErr = io.ErrShortWrite
						}
					}
				}
				if requestErr == nil {
					tuner.success(int64(len(chunk.Data)), latency)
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
		return fmt.Errorf("文件传输超时或连接断开: %w", ctx.Err())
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
