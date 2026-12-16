package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Headers a browser request may carry to the child, and headers of the
// child's reply passed back. Everything else (cookies, crypto and session
// headers) belongs to one hop only.
var (
	childRequestHeaders  = []string{"Content-Type", "Accept"}
	childResponseHeaders = []string{"Content-Type", "Content-Disposition", "X-JarPilot-Download-Length", "Retry-After", "Cache-Control"}
)

func childDisplayName(state *childState) string { return "下级控制端「" + state.cfg.Name + "」" }

// childURI maps a request for "<child>~<node>" to the child's own path.
func childURI(r *http.Request, fullID, childNodeID string) string {
	suffix := strings.TrimPrefix(r.URL.Path, "/api/nodes/"+fullID)
	target := &url.URL{Path: "/api/nodes/" + childNodeID + suffix, RawQuery: r.URL.RawQuery}
	return target.RequestURI()
}

func withQuery(uri, extra string) string {
	if strings.Contains(uri, "?") {
		return uri + "&" + extra
	}
	return uri + "?" + extra
}

// writeChildError reports a failure to reach or use the child. It never
// answers 401: the browser treats that as its own login expiring.
func writeChildError(w http.ResponseWriter, state *childState, err error) {
	var auth *childAuthError
	var noStaged *childNoStagedUploadError
	switch {
	case errors.Is(err, errOperationCancelled):
		writeErr(w, http.StatusBadRequest, err)
	case errors.As(err, &auth), errors.Is(err, errChildKeyChanged):
		writeErr(w, http.StatusBadGateway, fmt.Errorf("%s：%v", childDisplayName(state), err))
	case errors.As(err, &noStaged):
		writeErr(w, http.StatusBadGateway, fmt.Errorf("%s版本较旧，%v", childDisplayName(state), err))
	case errors.Is(err, context.Canceled):
		writeErr(w, http.StatusBadGateway, fmt.Errorf("%s：请求已中断", childDisplayName(state)))
	default:
		writeErr(w, http.StatusBadGateway, fmt.Errorf("%s不可达：%v", childDisplayName(state), err))
	}
}

// writeChildResponse streams the child's decrypted reply to the browser.
func writeChildResponse(w http.ResponseWriter, state *childState, resp *childResponse) {
	defer resp.Body.Close()
	if resp.Header.Get("Content-Disposition") != "" {
		defer state.transfer()() // a file download
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		message := readChildError(resp)
		code := resp.StatusCode
		if code == http.StatusUnauthorized {
			code = http.StatusBadGateway
		}
		writeErr(w, code, fmt.Errorf("%s拒绝：%s（请检查上级保存的下级账号及其权限）", childDisplayName(state), message))
		return
	}
	for _, name := range childResponseHeaders {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	buffer := make([]byte, 64<<10)
	flusher, _ := w.(http.Flusher)
	for {
		n, err := resp.Body.Read(buffer)
		if n > 0 {
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// proxyChildNode forwards one /api/nodes/{child~node}/... request. This
// server has already applied its own role, machine visibility, CSRF and audit
// checks; the child applies the stored account's permissions on top.
func (a *apiServer) proxyChildNode(w http.ResponseWriter, r *http.Request, state *childState, fullID, childNodeID string) {
	if state.client == nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("%s配置无效：%s", childDisplayName(state), state.err))
		return
	}
	uri := childURI(r, fullID, childNodeID)
	rest := childRestSegments(r, fullID)
	// Forward only endpoints this server knows: their extra checks are
	// mirrored in childAccessError, which a newer child's endpoint would skip.
	if lookupNodeRoute(r.Method, append([]string{childNodeID}, rest...)) == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径或方法"))
		return
	}
	staged := r.Header.Get("X-JarPilot-Staged-Upload")
	request := childRequest{method: r.Method, uri: uri, header: http.Header{}}
	for _, name := range childRequestHeaders {
		if value := r.Header.Get(name); value != "" {
			request.header.Set(name, value)
		}
	}
	if !safeMethod(r.Method) && staged == "" {
		if uploadRequest(r) {
			request.stream = r.Body
		} else {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				writeErr(w, requestErrorStatus(http.StatusBadRequest, err), err)
				return
			}
			request.body = developerDatabaseBody(a.roleOf(r), rest, body)
		}
	}
	if code, err := a.childAccessError(r.Context(), r, state, fullID, childNodeID, rest, request.body); err != nil {
		writeErr(w, code, err)
		return
	}
	if staged != "" && r.Method == http.MethodPost {
		a.proxyChildStagedUpload(w, r, state, uri, staged)
		return
	}
	if r.Method == http.MethodPost && len(rest) == 1 && rest[0] == "binary-service" && !a.callerHasBothBinaryServiceActions(r) {
		a.proxyCheckedChildBinaryService(w, r, state, uri)
		return
	}
	if request.stream != nil {
		defer state.transfer()()
	}
	terminalStart := r.Method == http.MethodPost && len(rest) == 2 && rest[0] == "terminal" && rest[1] == "start"
	consoleKind := childConsoleKind(r, rest)
	if consoleKind != "" {
		if cookie, err := r.Cookie(sessionCookieName); err != nil || len(cookie.Value) < 32 {
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("登录会话已失效，请重新登录"))
			return
		}
		// A child from 0.67.3 then serves the page through its web address.
		request.header.Set(consoleRelayAsk, "1")
	}
	remoteWeb := len(rest) >= 3 && rest[0] == "services" && rest[2] == "remote-web"
	if remoteWeb {
		code, err := a.childRemoteWebRequest(r, state, childNodeID, rest, &request)
		if err != nil {
			writeErr(w, code, err)
			return
		}
	}
	resp, err := state.client.do(r.Context(), request)
	if err != nil {
		if a.operationCancelled(r) {
			err = errOperationCancelled
		}
		writeChildError(w, state, err)
		return
	}
	if terminalStart && resp.StatusCode < 300 {
		resp = a.rememberChildTerminal(r, fullID, request.body, resp)
	}
	if !safeMethod(r.Method) && resp.StatusCode < 300 {
		if childChangesServices(rest) {
			// Show the change on the next page refresh instead of after the
			// next poll: read the child's list again before answering.
			a.refreshChildSoon(state)
		} else {
			a.children.wake(state.cfg.ID)
		}
	}
	switch {
	case consoleKind != "":
		a.writeChildConsoleResponse(w, r, state, fullID, consoleKind, resp)
	case remoteWeb && resp.StatusCode < 300:
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		if err != nil {
			writeChildError(w, state, err)
			return
		}
		data, err = a.childRemoteWebReply(r, state, data)
		if err != nil {
			writeChildError(w, state, err)
			return
		}
		writeChildResponse(w, state, &childResponse{StatusCode: resp.StatusCode, Header: resp.Header, Body: io.NopCloser(bytes.NewReader(data))})
	default:
		writeChildResponse(w, state, resp)
	}
}

// Remote frontend links name a second machine. Within a child both machines
// must belong to that child, and the user must be allowed to see the target
// here, as handleRemoteWeb requires locally. IDs are translated between the
// two ID spaces.
type childRemoteWebInput struct {
	TargetNode    string `json:"target_node"`
	TargetService string `json:"target_service"`
	Scope         string `json:"scope"`
	Path          string `json:"path"`
}

func (a *apiServer) childRemoteWebRequest(r *http.Request, state *childState, childNodeID string, rest []string, request *childRequest) (int, error) {
	p := a.principalOf(r)
	switch {
	case r.Method == http.MethodPost && len(rest) == 3:
		// Decode exactly as the child does (field names match without
		// regard to case), then send only the translated fields.
		var input childRemoteWebInput
		decoder := json.NewDecoder(bytes.NewReader(request.body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return http.StatusBadRequest, fmt.Errorf("远程前端参数无效: %w", err)
		}
		owner, target, ok := a.children.split(input.TargetNode)
		if !ok || owner != state {
			return http.StatusBadRequest, fmt.Errorf("下级控制端的机器只能关联同一下级控制端中的前端目录")
		}
		if !a.canViewNode(p, input.TargetNode) {
			return http.StatusNotFound, fmt.Errorf("目标机器不存在")
		}
		input.TargetNode = target
		request.body, _ = json.Marshal(input)
	case r.Method == http.MethodDelete && len(rest) == 4:
		var list struct {
			Links []remoteWebLink `json:"links"`
		}
		uri := (&url.URL{Path: "/api/nodes/" + childNodeID + "/services/" + rest[1] + "/remote-web"}).RequestURI()
		if _, err := state.client.getJSON(r.Context(), uri, 8<<20, &list); err != nil {
			return http.StatusBadGateway, fmt.Errorf("%s：%v", childDisplayName(state), err)
		}
		for _, link := range list.Links {
			if link.ID == rest[3] {
				if !a.canViewNode(p, state.cfg.ID+childNodeSeparator+link.TargetNode) {
					break
				}
				return 0, nil
			}
		}
		return http.StatusNotFound, fmt.Errorf("远程前端关联不存在")
	}
	return 0, nil
}

// childRemoteWebReply prefixes node IDs and drops links whose target this
// user may not see.
func (a *apiServer) childRemoteWebReply(r *http.Request, state *childState, data []byte) ([]byte, error) {
	p := a.principalOf(r)
	prefix := func(link *remoteWebLink) {
		if link.SourceNode != "" {
			link.SourceNode = state.cfg.ID + childNodeSeparator + link.SourceNode
		}
		if link.TargetNode != "" {
			link.TargetNode = state.cfg.ID + childNodeSeparator + link.TargetNode
		}
	}
	var list struct {
		Links *[]remoteWebLink `json:"links"`
	}
	if json.Unmarshal(data, &list) == nil && list.Links != nil {
		visible := []remoteWebLink{}
		for _, link := range *list.Links {
			prefix(&link)
			if a.canViewNode(p, link.TargetNode) {
				visible = append(visible, link)
			}
		}
		return json.Marshal(map[string]any{"links": visible})
	}
	var link remoteWebLink
	if json.Unmarshal(data, &link) == nil && link.ID != "" {
		prefix(&link)
		return json.Marshal(link)
	}
	return data, nil
}

// childChangesServices reports requests after which the machine list (its
// services and their states) is expected to differ.
func childChangesServices(rest []string) bool {
	if len(rest) == 0 {
		return true // removing the machine
	}
	switch rest[0] {
	case "label", "tomcat", "nacos", "binary-service", "containers", "existing-service", "agent", "reboot":
		return true
	case "services":
		if len(rest) <= 2 {
			return true
		}
		switch rest[2] {
		case "start", "stop", "restart", "jar", "file", "rollback", "container", "nacos":
			return true
		}
	}
	return false
}

func (a *apiServer) refreshChildSoon(state *childState) {
	if a.children == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.children.refresh(ctx, state)
}

// proxyChildStagedUpload completes a browser's chunked upload here, then
// re-sends the file to the child with the same chunked protocol and asks it
// to run the original request.
func (a *apiServer) proxyChildStagedUpload(w http.ResponseWriter, r *http.Request, state *childState, uri, stagedID string) {
	ext := ".bin"
	if strings.HasSuffix(r.URL.Path, "/jar") {
		ext = ".jar"
	}
	id, _, size, fields, err := a.takeStagedUpload(r, stagedID, ext)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	path := filepath.Join(a.paths.UploadsDir(), id)
	defer os.Remove(path)
	if isBinaryServiceNodePath(r.URL.Path) {
		if code, err := a.binaryServiceKindError(r, fields["kind"]); err != nil {
			writeErr(w, code, err)
			return
		}
	}
	a.forwardLocalUploadToChild(w, r, state, uri, id, path, size, fields)
}

func (a *apiServer) proxyCheckedChildBinaryService(w http.ResponseWriter, r *http.Request, state *childState, uri string) {
	id, _, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), err)
		return
	}
	path := filepath.Join(a.paths.UploadsDir(), id)
	defer os.Remove(path)
	if code, err := a.binaryServiceKindError(r, fields["kind"]); err != nil {
		writeErr(w, code, err)
		return
	}
	a.forwardLocalUploadToChild(w, r, state, uri, id, path, size, fields)
}

func (a *apiServer) forwardLocalUploadToChild(w http.ResponseWriter, r *http.Request, state *childState, uri, id, path string, size int64, fields map[string]string) {
	if a.operations != nil {
		if !a.operations.completeUpload(r, "文件已接收，正在转发到"+childDisplayName(state)) {
			writeErr(w, http.StatusBadRequest, errOperationCancelled)
			return
		}
		a.operations.registerFile(r, id)
	}
	var resp *childResponse
	childUpload, err := a.sendFileToChild(r, state, uri, id, path, size, fields)
	var noStaged *childNoStagedUploadError
	if errors.As(err, &noStaged) && size <= 2<<20 {
		if a.operationCancelled(r) {
			err = errOperationCancelled
		} else {
			a.operationPhase(r, childDisplayName(state)+"执行中", 0, 0)
			resp, err = a.postChildMultipart(r, state, uri, id, path, size, fields)
		}
	} else if err == nil {
		a.operationPhase(r, childDisplayName(state)+"执行中", 0, 0)
		resp, err = state.client.do(r.Context(), childRequest{method: http.MethodPost, uri: uri,
			header: http.Header{"X-JarPilot-Staged-Upload": {childUpload}}, body: []byte{}})
	}
	if err != nil {
		writeChildError(w, state, err)
		return
	}
	if resp.StatusCode < 300 {
		a.refreshChildSoon(state)
	}
	writeChildResponse(w, state, resp)
}

type childNoStagedUploadError struct {
	msg string
}

func (e *childNoStagedUploadError) Error() string { return "准备上传失败：" + e.msg }

// postChildMultipart sends a small staged upload as a plain multipart/form-data
// request when an older child controller (<= 0.67.4) does not yet mark the
// route as staged-upload capable.
func (a *apiServer) postChildMultipart(r *http.Request, state *childState, uri, fileID, path string, size int64, fields map[string]string) (*childResponse, error) {
	defer state.transfer()()
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	keys := make([]string, 0, len(fields))
	for key := range fields {
		if key != "file" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := form.WriteField(key, fields[key]); err != nil {
			return nil, err
		}
	}
	filename := fields["filename"]
	if filename == "" {
		filename = "upload.bin"
	}
	part, err := form.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	written, err := io.Copy(part, file)
	if err != nil {
		return nil, fmt.Errorf("读取暂存文件失败: %w", err)
	}
	if written != size {
		return nil, fmt.Errorf("暂存文件大小不匹配")
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	if a.operations != nil && !a.operations.waitFileUnpaused(r.Context(), fileID) || !a.transfer.sendLimiter().wait(r.Context().Done(), body.Len()) {
		return nil, a.transferError(r, r.Context().Err())
	}
	resp, err := state.client.do(r.Context(), childRequest{
		method: http.MethodPost,
		uri:    uri,
		header: http.Header{"Content-Type": {form.FormDataContentType()}},
		body:   body.Bytes(),
	})
	if err != nil {
		return nil, a.transferError(r, err)
	}
	return resp, nil
}

// childUploadKeepAliveInterval is how often a paused transfer asks the child to
// keep the chunks it has: the child drops an upload after 30 idle minutes.
var childUploadKeepAliveInterval = 5 * time.Minute

// chunkGate hands out the context that the chunks on their way share. Pausing
// cancels it, so that they stop at once, and puts a new one in its place.
type chunkGate struct {
	parent context.Context
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
}

func newChunkGate(parent context.Context) *chunkGate {
	g := &chunkGate{parent: parent}
	g.ctx, g.cancel = context.WithCancel(parent)
	return g
}

func (g *chunkGate) current() context.Context {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ctx
}

func (g *chunkGate) pauseChanged(paused bool) {
	if !paused {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cancel()
	g.ctx, g.cancel = context.WithCancel(g.parent)
}

// sendFileToChild uploads a local file to the child's staging area for uri
// and returns the child's upload ID. Progress shows in this server's task
// list, and the transfer can be paused and stopped from there.
func (a *apiServer) sendFileToChild(r *http.Request, state *childState, uri, fileID, path string, size int64, fields map[string]string) (string, error) {
	defer state.transfer()()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	tracked := a.operations != nil && operationID(r) != ""
	if tracked {
		a.operations.startFileTransfer(fileID, childDisplayName(state), size)
		if !a.operations.setFileCancel(fileID, cancel) {
			return "", errOperationCancelled
		}
		defer a.operations.finishFileTransfer(fileID)
	}
	gate := newChunkGate(ctx)
	if tracked {
		a.operations.setFilePause(fileID, gate.pauseChanged)
	}
	// unpaused waits while the transfer is paused; an error ends the transfer.
	unpaused := func() error {
		if tracked && !a.operations.waitFileUnpaused(ctx, fileID) && a.operationCancelled(r) {
			return errOperationCancelled
		}
		return ctx.Err()
	}
	if err := unpaused(); err != nil {
		return "", a.transferError(r, err)
	}
	initBody, _ := json.Marshal(map[string]any{"size": size, "filename": fields["filename"], "fields": fields})
	resp, err := state.client.do(ctx, childRequest{method: http.MethodPost, uri: withQuery(uri, "upload_stage=init"),
		header: http.Header{"Content-Type": {"application/json"}}, body: initBody})
	if err != nil {
		return "", a.transferError(r, err)
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		msg := readChildError(resp)
		if resp.StatusCode == http.StatusNotFound && strings.Contains(msg, "不支持分片上传") {
			// The caller may send the whole file next: not while paused.
			if err := unpaused(); err != nil {
				return "", a.transferError(r, err)
			}
			return "", &childNoStagedUploadError{msg: msg}
		}
		return "", fmt.Errorf("准备上传失败：%s", msg)
	}
	var created struct {
		UploadID  string `json:"upload_id"`
		ChunkSize int64  `json:"chunk_size"`
		Chunks    int    `json:"chunks"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&created)
	_ = resp.Body.Close()
	if err != nil || created.UploadID == "" || created.ChunkSize < 4<<10 || created.ChunkSize > 64<<20 ||
		int64(created.Chunks) != (size+created.ChunkSize-1)/created.ChunkSize {
		return "", fmt.Errorf("下级控制端返回的分片参数无效")
	}
	cancelRemote := func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if resp, err := state.client.do(cleanup, childRequest{method: http.MethodPost, uri: withQuery(uri, "upload_stage=cancel"),
			header: http.Header{"X-JarPilot-Upload-ID": {created.UploadID}}, body: []byte{}}); err == nil {
			_ = resp.Body.Close()
		}
	}
	file, err := os.Open(path)
	if err != nil {
		cancelRemote()
		return "", err
	}
	defer file.Close()
	if tracked {
		finished := make(chan struct{})
		defer close(finished)
		go func() {
			ticker := time.NewTicker(childUploadKeepAliveInterval)
			defer ticker.Stop()
			for {
				select {
				case <-finished:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				if resumed, _ := a.operations.filePause(fileID); resumed == nil {
					continue
				}
				// Children before 0.68.2 refuse this stage. They drop the upload
				// after their idle time, and the next chunk reports that.
				once, done := context.WithTimeout(ctx, 30*time.Second)
				if resp, err := state.client.do(once, childRequest{method: http.MethodPost, uri: withQuery(uri, "upload_stage=keepalive"),
					header: http.Header{"X-JarPilot-Upload-ID": {created.UploadID}}, body: []byte{}}); err == nil {
					_ = resp.Body.Close()
				}
				done()
			}
		}()
	}
	// sendChunk sends one chunk, and again from the start when a pause cut it
	// off: that is no failure and uses up no retry. The child takes a chunk it
	// already has without storing it twice.
	sendChunk := func(index int, chunk []byte) error {
		for {
			// Taken before the wait: a pause that begins after it ends this one.
			chunkCtx := gate.current()
			if err := unpaused(); err != nil {
				return err
			}
			err := chunkCtx.Err()
			if err == nil && !a.transfer.sendLimiter().wait(chunkCtx.Done(), len(chunk)) {
				err = chunkCtx.Err()
			}
			if err == nil {
				err = sendChildChunk(chunkCtx, state, uri, created.UploadID, index, chunk)
			}
			if err == nil || chunkCtx.Err() == nil || ctx.Err() != nil || a.operationCancelled(r) {
				return err
			}
		}
	}
	var sent int64
	var firstErr error
	var errMu sync.Mutex
	jobs := make(chan int)
	var wg sync.WaitGroup
	workers := 4
	if created.Chunks < workers {
		workers = created.Chunks
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buffer := make([]byte, created.ChunkSize)
			for index := range jobs {
				offset := int64(index) * created.ChunkSize
				length := created.ChunkSize
				if remaining := size - offset; remaining < length {
					length = remaining
				}
				chunk := buffer[:length]
				if n, err := file.ReadAt(chunk, offset); int64(n) != length {
					errMu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("读取暂存文件失败: %v", err)
					}
					errMu.Unlock()
					cancel()
					continue
				}
				if err := sendChunk(index, chunk); err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					cancel()
					continue
				}
				done := atomic.AddInt64(&sent, length)
				if tracked && !a.operations.fileProgress(fileID, done) {
					cancel()
				}
			}
		}()
	}
	for index := 0; index < created.Chunks; index++ {
		if ctx.Err() != nil {
			break
		}
		select {
		case jobs <- index:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr == nil && ctx.Err() != nil {
		firstErr = ctx.Err()
	}
	if firstErr != nil {
		cancelRemote()
		return "", a.transferError(r, firstErr)
	}
	return created.UploadID, nil
}

func (a *apiServer) transferError(r *http.Request, err error) error {
	if a.operationCancelled(r) {
		return errOperationCancelled
	}
	return err
}

// sendChildChunk uploads one chunk, retrying transient failures.
func sendChildChunk(ctx context.Context, state *childState, uri, uploadID string, index int, chunk []byte) error {
	sum := sha256.Sum256(chunk)
	want := hex.EncodeToString(sum[:])
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(1<<uint(attempt-1)) * time.Second):
			}
		}
		resp, err := state.client.do(ctx, childRequest{method: http.MethodPost, uri: withQuery(uri, "upload_stage=chunk"),
			header: http.Header{"Content-Type": {"application/octet-stream"}, "X-JarPilot-Upload-ID": {uploadID}, "X-JarPilot-Chunk-Index": {fmt.Sprint(index)}},
			body:   chunk})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var auth *childAuthError
			if errors.As(err, &auth) || errors.Is(err, errChildKeyChanged) {
				return err
			}
			last = err
			continue
		}
		if resp.StatusCode == http.StatusOK {
			// The child answers with the digest of what it stored (0.63.0 on).
			var stored struct {
				SHA256 string `json:"sha256"`
			}
			err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&stored)
			_ = resp.Body.Close()
			if err == nil && stored.SHA256 != "" && stored.SHA256 != want {
				return fmt.Errorf("上传分片 %d 失败：%s保存的内容与原文件不一致", index+1, childDisplayName(state))
			}
			return nil
		}
		message := readChildError(resp)
		last = fmt.Errorf("上传分片 %d 失败：%s", index+1, message)
		if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusConflict {
			return last
		}
	}
	return last
}

// splitChildTargets separates this server's machines from each child's,
// keeping the order in which children first appear.
func (a *apiServer) splitChildTargets(targets []string) (local []string, byChild map[string][]string, order []string) {
	byChild = map[string][]string{}
	for _, target := range targets {
		state, childNodeID, ok := a.children.split(target)
		if !ok {
			local = append(local, target)
			continue
		}
		if _, seen := byChild[state.cfg.ID]; !seen {
			order = append(order, state.cfg.ID)
		}
		byChild[state.cfg.ID] = append(byChild[state.cfg.ID], childNodeID)
	}
	return local, byChild, order
}

// upgradeChildAgents hands one child its share of a batch Agent upgrade.
func (a *apiServer) upgradeChildAgents(r *http.Request, childID string, nodeIDs []string, fileID, path string, size int64, fields map[string]string) []map[string]any {
	state := a.children.get(childID)
	fail := func(message string, skipped bool) []map[string]any {
		out := make([]map[string]any, 0, len(nodeIDs))
		for _, nodeID := range nodeIDs {
			full := childID + childNodeSeparator + nodeID
			entry := map[string]any{"node": full, "node_name": a.children.nodeLabel(full), "ok": false, "error": message}
			if skipped {
				entry["skipped"] = true
			}
			out = append(out, entry)
		}
		return out
	}
	if state == nil || state.client == nil {
		return fail("下级控制端不存在或配置无效", false)
	}
	childFields := make(map[string]string, len(fields))
	for key, value := range fields {
		childFields[key] = value
	}
	childFields["targets"] = strings.Join(nodeIDs, ",")
	a.operationPhase(r, "正在转发到"+childDisplayName(state), 0, 0)
	upload, err := a.sendFileToChild(r, state, "/api/agents/upgrade", fileID, path, size, childFields)
	if err != nil {
		if errors.Is(err, errOperationCancelled) {
			return fail("操作已终止，未开始此节点", true)
		}
		return fail(fmt.Sprintf("%s：%v", childDisplayName(state), err), false)
	}
	a.operationPhase(r, childDisplayName(state)+"正在升级 Agent", 0, 0)
	resp, err := state.client.do(r.Context(), childRequest{method: http.MethodPost, uri: "/api/agents/upgrade",
		header: http.Header{"X-JarPilot-Staged-Upload": {upload}}, body: []byte{}})
	if err != nil {
		return fail(fmt.Sprintf("%s：%v", childDisplayName(state), err), false)
	}
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Sprintf("%s：%s", childDisplayName(state), readChildError(resp)), false)
	}
	var out struct {
		Results []map[string]any `json:"results"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	_ = resp.Body.Close()
	if err != nil || json.Unmarshal(data, &out) != nil {
		return fail(childDisplayName(state)+"返回的结果无法解析", false)
	}
	a.children.wake(state.cfg.ID)
	for _, entry := range out.Results {
		if node, ok := entry["node"].(string); ok {
			entry["node"] = childID + childNodeSeparator + node
		}
		if name, ok := entry["node_name"].(string); ok {
			entry["node_name"] = state.cfg.Name + " / " + name
		}
	}
	return out.Results
}

// writeNodesWithChildren answers GET /api/nodes with this server's machines
// followed by the visible machines of its children.
func (a *apiServer) writeNodesWithChildren(w http.ResponseWriter, p principal, local []NodeView) {
	items := make([]json.RawMessage, 0, len(local))
	for _, view := range local {
		data, err := json.Marshal(view)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		items = append(items, data)
	}
	for _, node := range a.children.nodes() {
		var head struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(node, &head) == nil && a.canViewNode(p, head.ID) {
			items = append(items, node)
		}
	}
	a.children.childServerHeaders(w)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, bytes.NewReader(jsonArray(items)))
}
