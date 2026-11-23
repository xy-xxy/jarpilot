package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

const (
	downloadWorkers = 64
	// downloadWindow bounds the chunks of one download that were requested but
	// not yet written to the browser (64 MiB). It is wider than the worker count
	// so that a slow chunk does not idle the other workers on a fast link.
	downloadWindow = 4 * downloadWorkers
)

// streamAgentFile keeps one authenticated Agent connection for the whole
// download. Each bounded RPC returns raw bytes encoded by the shared protocol.
func (a *apiServer) streamAgentFile(w http.ResponseWriter, r *http.Request, nodeID, service, action, scope string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
		return
	}
	role := a.roleOf(r)
	if (action == proto.ActionNginxReadChunk && !canManageProxy(role)) ||
		(action == proto.ActionReadFileChunk && !canAddService(role)) ||
		(action == proto.ActionMachineFileChunk && !a.machineFilesAllowed(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权下载该文件"))
		return
	}
	file := r.URL.Query().Get("path")
	if file == "" || strings.HasSuffix(file, "/") {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请选择要下载的文件"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	var conn *agentConn
	var supported bool
	if entry != nil {
		conn, supported = entry.conn, entry.info.FileDownload
	}
	a.hub.mu.Unlock()
	if conn == nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("节点当前离线"))
		return
	}
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("该 Agent 尚不支持文件下载，请更新 Agent"))
		return
	}
	readChunk := func(ctx context.Context, offset int64, revision string) (proto.FileChunkResult, error) {
		request := proto.FileChunkPayload{Path: file, Scope: scope, Limit: proto.MaxFileDownloadChunk, Offset: offset, Revision: revision}
		data, err := a.hub.callConnCancel(conn, action, service, request, 3*time.Minute, ctx.Done())
		if err != nil {
			return proto.FileChunkResult{}, err
		}
		var chunk proto.FileChunkResult
		if err := json.Unmarshal(data, &chunk); err != nil {
			return proto.FileChunkResult{}, err
		}
		if chunk.Size < 0 || chunk.Revision == "" || len(chunk.Data) > proto.MaxFileDownloadChunk ||
			int64(len(chunk.Data)) > chunk.Size-offset {
			return proto.FileChunkResult{}, fmt.Errorf("Agent 返回了无效文件分块")
		}
		return chunk, nil
	}
	first, err := readChunk(r.Context(), 0, "")
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("读取文件失败: %w", err))
		return
	}
	if first.Size > 0 && len(first.Data) == 0 {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 返回了空文件分块"))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	filename := path.Base(strings.ReplaceAll(file, "\\", "/"))
	if action == proto.ActionMachineFileChunk && r.URL.Query().Get("download_name") != "" {
		filename = path.Base(strings.ReplaceAll(r.URL.Query().Get("download_name"), "\\", "/"))
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Header().Set("Content-Length", strconv.FormatInt(first.Size, 10))
	w.Header().Set("X-JarPilot-Download-Length", strconv.FormatInt(first.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(first.Data); err != nil {
		return
	}
	if int64(len(first.Data)) == first.Size {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	type downloadPart struct {
		offset int64
		chunk  proto.FileChunkResult
		err    error
	}
	remaining := first.Size - int64(len(first.Data))
	workers := int((remaining + proto.MaxFileDownloadChunk - 1) / proto.MaxFileDownloadChunk)
	if workers > downloadWorkers {
		workers = downloadWorkers
	}
	jobs := make(chan int64)
	// A slot is taken before a chunk is requested and freed once it is written.
	// Offsets are requested in order, so the chunk the writer waits for always
	// holds a slot and the window cannot deadlock.
	window := make(chan struct{}, downloadWindow)
	parts := make(chan downloadPart, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				var offset int64
				select {
				case <-ctx.Done():
					return
				case next, ok := <-jobs:
					if !ok {
						return
					}
					offset = next
				}
				chunk, readErr := readChunk(ctx, offset, first.Revision)
				select {
				case <-ctx.Done():
					return
				case parts <- downloadPart{offset: offset, chunk: chunk, err: readErr}:
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for offset := int64(len(first.Data)); offset < first.Size; offset += proto.MaxFileDownloadChunk {
			select {
			case <-ctx.Done():
				return
			case window <- struct{}{}:
			}
			select {
			case <-ctx.Done():
				return
			case jobs <- offset:
			}
		}
	}()
	defer func() { cancel(); wg.Wait() }()
	next := int64(len(first.Data))
	pending := make(map[int64]proto.FileChunkResult, workers)
	for next < first.Size {
		var part downloadPart
		select {
		case <-ctx.Done():
			return
		case part = <-parts:
		}
		expected := int64(proto.MaxFileDownloadChunk)
		if remain := first.Size - part.offset; remain < expected {
			expected = remain
		}
		if part.err != nil || part.chunk.Size != first.Size || part.chunk.Revision != first.Revision || int64(len(part.chunk.Data)) != expected {
			log.Printf("节点 %s 文件下载中断 %s: %v", nodeID, file, part.err)
			return
		}
		pending[part.offset] = part.chunk
		for {
			chunk, ok := pending[next]
			if !ok {
				break
			}
			if _, err := w.Write(chunk.Data); err != nil {
				return
			}
			delete(pending, next)
			next += int64(len(chunk.Data))
			<-window
		}
	}
}
