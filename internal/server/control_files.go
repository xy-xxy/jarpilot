package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"jarpilot/internal/proto"
)

// A grant belongs to one upload operation on one authenticated connection.
// File IDs alone do not authorize reads. Reconnects do not inherit grants.
type fileGrant struct {
	file             *os.File
	fileID           string
	size             int64
	expires          time.Time // without the time spent paused, see expired
	progress         func(int64) bool
	workers          func(int)
	lastWorkers      int
	lastWorkersEpoch uint64
	chunkLimit       int64
	readBytes        int64
	readChunks       map[int64]bool
	// pausedDuration says how long the distribution has been paused since the
	// grant was given, and paused returns a channel that closes when the pause
	// going on now ends, nil when there is none. Both are nil for a transfer
	// that cannot be paused.
	pausedDuration func() time.Duration
	paused         func() <-chan struct{}
	// replyPaused: the Agent understands FileChunk.Paused. An older one takes
	// it for a broken chunk, so its requests wait here instead.
	replyPaused bool
}

// pausedChunkRetryMS is how soon an Agent asks again for a chunk it was not
// sent because the distribution is paused.
const pausedChunkRetryMS = 500

// expired: the time a transfer may take does not run while it is paused.
func (g *fileGrant) expired() bool {
	expires := g.expires
	if g.pausedDuration != nil {
		expires = expires.Add(g.pausedDuration())
	}
	return !time.Now().Before(expires)
}

// held returns a channel that closes when chunks may be sent again, nil when
// they may be now. A file that has been sent in full is not held back any
// more: a chunk asked for once more only lets this Agent finish.
func (g *fileGrant) held() <-chan struct{} {
	if g.paused == nil || g.progress != nil && g.readBytes >= g.size {
		return nil
	}
	return g.paused()
}

// setFilePause lets the distribution behind a grant be paused.
func (c *agentConn) setFilePause(id string, replyPaused bool, paused func() <-chan struct{}, pausedDuration func() time.Duration) {
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	if grant := c.files[id]; grant != nil {
		grant.replyPaused, grant.paused, grant.pausedDuration = replyPaused, paused, pausedDuration
	}
}

// fileRequestHeld returns a channel to wait for before answering a chunk
// request, nil to answer it now. Only requests of Agents that do not
// understand a paused reply are held.
func (c *agentConn) fileRequestHeld(msg *proto.Message) <-chan struct{} {
	var p proto.FileChunkRequest
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	g := c.files[p.TransferID]
	if g == nil || g.fileID != p.FileID || g.replyPaused {
		return nil
	}
	return g.held()
}

func controlWriteTimeout(m *proto.Message) time.Duration {
	if m != nil && m.Type == proto.TypeFileResponse {
		return 4 * time.Minute
	}
	return 10 * time.Second
}

func (c *agentConn) setFileChunkLimit(id string, limit int64) {
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	if grant := c.files[id]; grant != nil && limit > 0 && limit <= proto.FileChunkSize {
		grant.chunkLimit = limit
	}
}

func (c *agentConn) setFileWorkerReporter(id string, report func(int)) {
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	if grant := c.files[id]; grant != nil {
		grant.workers = report
	}
}

func (c *agentConn) allowFile(dir, fileID string, size int64, timeout time.Duration, progress ...func(int64) bool) (string, func(), error) {
	if !fileIDRe.MatchString(fileID) || size < 0 || size > proto.MaxFileSize {
		return "", nil, fmt.Errorf("非法文件传输参数")
	}
	f, err := os.Open(filepath.Join(dir, fileID))
	if err != nil {
		return "", nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		f.Close()
		return "", nil, fmt.Errorf("暂存文件大小或类型无效")
	}
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		f.Close()
		return "", nil, err
	}
	id := hex.EncodeToString(buf[:])
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	if c.filesClosed {
		f.Close()
		return "", nil, fmt.Errorf("节点连接已断开")
	}
	if c.files == nil {
		c.files = map[string]*fileGrant{}
	}
	var report func(int64) bool
	if len(progress) > 0 {
		report = progress[0]
	}
	c.files[id] = &fileGrant{file: f, fileID: fileID, size: size, expires: time.Now().Add(timeout), progress: report}
	return id, func() {
		c.fileMu.Lock()
		defer c.fileMu.Unlock()
		if g := c.files[id]; g != nil {
			delete(c.files, id)
			g.file.Close()
		}
	}, nil
}

func (c *agentConn) closeFiles() {
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	c.filesClosed = true
	for id, g := range c.files {
		g.file.Close()
		delete(c.files, id)
	}
}

func (c *agentConn) fileResponse(msg *proto.Message) *proto.Message {
	reply, _ := c.answerFileRequest(msg)
	return reply
}

// answerFileRequest answers one chunk request. While the distribution is
// paused the reply has no data and paused is true: nothing is read, and the
// chunk does not count as sent.
func (c *agentConn) answerFileRequest(msg *proto.Message) (reply *proto.Message, paused bool) {
	out := &proto.Message{Type: proto.TypeFileResponse, ID: msg.ID}
	var p proto.FileChunkRequest
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		out.Error = "非法文件读取请求"
		return out, false
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	g := c.files[p.TransferID]
	if g == nil || g.fileID != p.FileID || g.expired() {
		out.Error = "文件传输授权不存在或已过期"
		return out, false
	}
	if g.workers != nil && p.Concurrency >= 1 && p.Concurrency <= 64 && (p.ConcurrencyEpoch > g.lastWorkersEpoch || g.lastWorkers == 0) {
		g.lastWorkers = p.Concurrency
		g.lastWorkersEpoch = p.ConcurrencyEpoch
		g.workers(p.Concurrency)
	}
	if p.Offset < 0 || p.Offset > g.size {
		out.Error = "文件读取偏移无效"
		return out, false
	}
	step := int64(proto.FileChunkSize)
	if g.chunkLimit > 0 {
		step = g.chunkLimit
	}
	if p.Offset%step != 0 {
		out.Error = "文件读取偏移未按分块对齐"
		return out, false
	}
	if g.replyPaused && g.held() != nil {
		out.Data, _ = json.Marshal(proto.FileChunk{TransferID: p.TransferID, FileID: p.FileID, Offset: p.Offset, Paused: true, RetryAfterMS: pausedChunkRetryMS})
		out.OK = true
		return out, true
	}
	size := g.size - p.Offset
	if size > proto.FileChunkSize {
		size = proto.FileChunkSize
	}
	if g.chunkLimit > 0 && size > g.chunkLimit {
		size = g.chunkLimit
	}
	buf := make([]byte, int(size))
	n, err := g.file.ReadAt(buf, p.Offset)
	if err != nil && err != io.EOF || int64(n) != size {
		out.Error = "读取暂存文件失败"
		return out, false
	}
	if g.progress != nil {
		if g.readChunks == nil {
			g.readChunks = make(map[int64]bool)
		}
		if !g.readChunks[p.Offset] {
			g.readChunks[p.Offset] = true
			g.readBytes += int64(n)
			if !g.progress(g.readBytes) {
				out.Error = "文件传输已终止"
				return out, false
			}
		}
	}
	out.Data, _ = json.Marshal(proto.FileChunk{TransferID: p.TransferID, FileID: p.FileID, Offset: p.Offset, Data: buf[:n], EOF: p.Offset+int64(n) == g.size})
	out.OK = true
	return out, false
}
