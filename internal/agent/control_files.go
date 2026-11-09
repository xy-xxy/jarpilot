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
	return c.downloadFile(fileID, dst, wantSHA, baseURL)
}

// Each TCP session owns a separate client, including when reverse and forward connections coexist.
type controlFileClient struct {
	send         func(*proto.Message) error
	mu           sync.Mutex
	seq          uint64
	pending      map[string]chan *proto.Message
	done         chan struct{}
	closed       bool
	chunkTimeout time.Duration
	totalTimeout time.Duration
}

func newControlFileClient(send func(*proto.Message) error) *controlFileClient {
	return &controlFileClient{send: send, pending: make(map[string]chan *proto.Message), done: make(chan struct{}),
		chunkTimeout: 30 * time.Second, totalTimeout: 10 * time.Minute}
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
	if err := f.send(&proto.Message{Type: proto.TypeFileRequest, ID: id, Payload: payload}); err != nil {
		return nil, fmt.Errorf("发送文件分块请求失败: %w", err)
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
	return f.downloadWithTimeout(fileID, dst, wantSHA, size, transferID, f.totalTimeout, f.chunkTimeout, 0)
}

func (f *controlFileClient) downloadUpgrade(fileID, dst, wantSHA string, size int64, transferID string) error {
	return f.downloadWithTimeout(fileID, dst, wantSHA, size, transferID, proto.AgentUpgradeTimeout(size), 2*time.Minute, 2)
}

func (f *controlFileClient) downloadJar(fileID, dst, wantSHA string, size int64, transferID string) error {
	return f.downloadWithTimeout(fileID, dst, wantSHA, size, transferID, proto.AgentUpgradeTimeout(size), 2*time.Minute, 2)
}

func (f *controlFileClient) downloadWithTimeout(fileID, dst, wantSHA string, size int64, transferID string, totalTimeout, chunkTimeout time.Duration, retries int) (err error) {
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
	h := sha256.New()
	var offset int64
	for {
		select {
		case <-f.done:
			return fmt.Errorf("文件传输连接已断开")
		case <-ctx.Done():
			return fmt.Errorf("文件传输超时: %w", ctx.Err())
		default:
		}
		var msg *proto.Message
		for attempt := 0; ; attempt++ {
			msg, err = f.requestWithTimeout(ctx, proto.FileChunkRequest{TransferID: transferID, FileID: fileID, Offset: offset}, chunkTimeout)
			if err == nil || attempt >= retries || !errors.Is(err, errFileChunkTimeout) {
				break
			}
		}
		if err != nil {
			return err
		}
		if !msg.OK {
			return fmt.Errorf("控制端文件传输失败: %s", msg.Error)
		}
		var chunk proto.FileChunk
		if err := json.Unmarshal(msg.Data, &chunk); err != nil {
			return fmt.Errorf("非法文件分块响应: %w", err)
		}
		if chunk.TransferID != transferID || chunk.FileID != fileID || chunk.Offset != offset {
			return fmt.Errorf("文件分块标识或偏移不匹配")
		}
		n := int64(len(chunk.Data))
		if n > proto.FileChunkSize || n > size-offset || (n == 0 && !chunk.EOF) || chunk.EOF != (offset+n == size) {
			return fmt.Errorf("文件分块大小或结束标识不匹配")
		}
		if _, err := io.MultiWriter(out, h).Write(chunk.Data); err != nil {
			return fmt.Errorf("写入文件分块失败: %w", err)
		}
		offset += n
		if chunk.EOF {
			if !bytes.Equal(h.Sum(nil), want) {
				return fmt.Errorf("文件 SHA256 校验失败")
			}
			return nil
		}
	}
}
