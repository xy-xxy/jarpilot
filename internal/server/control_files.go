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
	file       *os.File
	fileID     string
	size       int64
	expires    time.Time
	progress   func(int64)
	chunkLimit int64
}

func controlWriteTimeout(m *proto.Message) time.Duration {
	if m != nil && m.Type == proto.TypeFileResponse {
		return 2 * time.Minute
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

func (c *agentConn) allowFile(dir, fileID string, size int64, timeout time.Duration, progress ...func(int64)) (string, func(), error) {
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
	var report func(int64)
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
	out := &proto.Message{Type: proto.TypeFileResponse, ID: msg.ID}
	var p proto.FileChunkRequest
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		out.Error = "非法文件读取请求"
		return out
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	g := c.files[p.TransferID]
	if g == nil || g.fileID != p.FileID || !time.Now().Before(g.expires) {
		out.Error = "文件传输授权不存在或已过期"
		return out
	}
	if p.Offset < 0 || p.Offset > g.size {
		out.Error = "文件读取偏移无效"
		return out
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
		return out
	}
	out.Data, _ = json.Marshal(proto.FileChunk{TransferID: p.TransferID, FileID: p.FileID, Offset: p.Offset, Data: buf[:n], EOF: p.Offset+int64(n) == g.size})
	out.OK = true
	if g.progress != nil {
		g.progress(p.Offset + int64(n))
	}
	return out
}
