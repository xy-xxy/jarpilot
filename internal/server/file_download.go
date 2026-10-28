package server

import (
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"jarpilot/internal/proto"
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
		(action == proto.ActionReadFileChunk && !canAddService(role)) {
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
	request := proto.FileChunkPayload{Path: file, Scope: scope, Limit: proto.MaxFileDownloadChunk}
	readChunk := func() (proto.FileChunkResult, error) {
		data, err := a.hub.callConn(conn, action, service, request, rpcTimeout)
		if err != nil {
			return proto.FileChunkResult{}, err
		}
		var chunk proto.FileChunkResult
		if err := json.Unmarshal(data, &chunk); err != nil {
			return proto.FileChunkResult{}, err
		}
		if chunk.Size < 0 || chunk.Revision == "" || len(chunk.Data) > proto.MaxFileDownloadChunk ||
			int64(len(chunk.Data)) > chunk.Size-request.Offset {
			return proto.FileChunkResult{}, fmt.Errorf("Agent 返回了无效文件分块")
		}
		return chunk, nil
	}
	first, err := readChunk()
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("读取文件失败: %w", err))
		return
	}
	if first.Size > 0 && len(first.Data) == 0 {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 返回了空文件分块"))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(file)}))
	w.Header().Set("Content-Length", strconv.FormatInt(first.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(first.Data); err != nil {
		return
	}
	request.Revision = first.Revision
	request.Offset = int64(len(first.Data))
	for request.Offset < first.Size {
		if err := r.Context().Err(); err != nil {
			return
		}
		chunk, err := readChunk()
		if err != nil || chunk.Size != first.Size || chunk.Revision != first.Revision || len(chunk.Data) == 0 {
			log.Printf("节点 %s 文件下载中断 %s: %v", nodeID, file, err)
			return
		}
		if _, err := w.Write(chunk.Data); err != nil {
			return
		}
		request.Offset += int64(len(chunk.Data))
	}
}
