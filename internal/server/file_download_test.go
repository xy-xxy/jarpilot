package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestFileTreeDownloadsStreamBytesAndEnforceRoles(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []struct{ name, role string }{{"dev", "developer"}, {"ops", "operator"}, {"viewer", "viewer"}} {
		if err := accounts.create(account.name, account.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(account.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	content := bytes.Repeat([]byte{0, 255, 1, 10}, proto.MaxFileDownloadChunk/4+80)
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actions []string
	var actionsMu sync.Mutex
	conn.writeFn = func(m *proto.Message) error {
		var p proto.FileChunkPayload
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			return err
		}
		actionsMu.Lock()
		actions = append(actions, m.Action)
		actionsMu.Unlock()
		if p.Limit != proto.MaxFileDownloadChunk || p.Path != "assets/data.bin" || p.Offset < 0 || p.Offset > int64(len(content)) ||
			(p.Offset != 0 && p.Revision != "revision-1") {
			t.Errorf("unexpected chunk request: %+v", p)
		}
		end := p.Offset + int64(p.Limit)
		if end > int64(len(content)) {
			end = int64(len(content))
		}
		data, _ := json.Marshal(proto.FileChunkResult{Data: content[p.Offset:end], Size: int64(len(content)), Revision: "revision-1"})
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", FileDownload: true}, conn: conn}
	h := newHandler(hub, &Config{Token: "token"}, paths, nil, accounts)
	request := func(user, route string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, route, nil)
		r.SetBasicAuth(user, "test-password-123")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	filePath := url.QueryEscape("assets/data.bin")
	for _, tc := range []struct {
		user, route, action, scope string
		status                     int
	}{
		{"dev", "/api/nodes/n/services/app/files/download?scope=web:0&path=" + filePath, proto.ActionReadFileChunk, "web:0", 200},
		{"ops", "/api/nodes/n/services/app/files/download?path=" + filePath, proto.ActionReadFileChunk, "", 200},
		{"dev", "/api/nodes/n/nginx/download?path=" + filePath, proto.ActionNginxReadChunk, "", 200},
		{"viewer", "/api/nodes/n/services/app/files/download?path=" + filePath, "", "", 403},
		{"ops", "/api/nodes/n/nginx/download?path=" + filePath, "", "", 403},
	} {
		before := len(actions)
		w := request(tc.user, tc.route)
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.user, tc.route, w.Code, w.Body.String())
		}
		if tc.status != 200 {
			if len(actions) != before {
				t.Fatal("unauthorized download reached Agent")
			}
			continue
		}
		if !bytes.Equal(w.Body.Bytes(), content) || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-JarPilot-Download-Length") != strconv.Itoa(len(content)) ||
			!strings.Contains(w.Header().Get("Content-Disposition"), "data.bin") || len(actions) != before+2 || actions[before] != tc.action {
			t.Fatalf("download changed bytes or metadata: %s %d calls", tc.route, len(actions)-before)
		}
	}
	before := len(actions)
	hub.nodes["n"].info.FileDownload = false
	if w := request("dev", "/api/nodes/n/nginx/download?path="+filePath); w.Code != 400 || len(actions) != before {
		t.Fatalf("unsupported Agent still received download: %d", w.Code)
	}
}

func TestMachineDownloadFetchesChunksConcurrentlyAndWritesInOrder(t *testing.T) {
	content := append(bytes.Repeat([]byte("a"), proto.MaxFileDownloadChunk), bytes.Repeat([]byte("b"), proto.MaxFileDownloadChunk)...)
	content = append(content, bytes.Repeat([]byte("c"), proto.MaxFileDownloadChunk)...)
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	requests := make(chan *proto.Message, 2)
	respond := func(message *proto.Message) {
		var request proto.FileChunkPayload
		_ = json.Unmarshal(message.Payload, &request)
		end := request.Offset + proto.MaxFileDownloadChunk
		if end > int64(len(content)) {
			end = int64(len(content))
		}
		data, _ := json.Marshal(proto.FileChunkResult{Data: content[request.Offset:end], Size: int64(len(content)), Revision: "revision-1"})
		conn.pendingMu.Lock()
		waiter := conn.pending[message.ID]
		delete(conn.pending, message.ID)
		conn.pendingMu.Unlock()
		waiter <- &proto.Message{OK: true, Data: data}
	}
	conn.writeFn = func(message *proto.Message) error {
		var request proto.FileChunkPayload
		_ = json.Unmarshal(message.Payload, &request)
		if request.Offset == 0 {
			respond(message)
		} else {
			requests <- message
		}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", FileDownload: true}, conn: conn}
	a := &apiServer{hub: hub}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/nodes/n/machine-files/download?path=%2Ftmp%2Ftest.bin", nil).WithContext(ctx), principal{Role: "admin"})
	w := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() { a.streamAgentFile(w, r, "n", "", proto.ActionMachineFileChunk, ""); close(finished) }()
	var later []*proto.Message
	for len(later) < 2 {
		select {
		case request := <-requests:
			later = append(later, request)
		case <-time.After(2 * time.Second):
			t.Fatal("download waited for one chunk before requesting the next")
		}
	}
	respond(later[1])
	respond(later[0])
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("download did not finish")
	}
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), content) {
		t.Fatalf("parallel download changed bytes: status=%d size=%d", w.Code, w.Body.Len())
	}
}

func TestMachineDownloadStopsWhenBrowserCancels(t *testing.T) {
	content := bytes.Repeat([]byte("x"), 2*proto.MaxFileDownloadChunk)
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	started := make(chan struct{}, 1)
	conn.writeFn = func(message *proto.Message) error {
		var request proto.FileChunkPayload
		_ = json.Unmarshal(message.Payload, &request)
		if request.Offset != 0 {
			started <- struct{}{}
			return nil
		}
		data, _ := json.Marshal(proto.FileChunkResult{Data: content[:proto.MaxFileDownloadChunk], Size: int64(len(content)), Revision: "revision-1"})
		conn.pendingMu.Lock()
		waiter := conn.pending[message.ID]
		delete(conn.pending, message.ID)
		conn.pendingMu.Unlock()
		waiter <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", FileDownload: true}, conn: conn}
	a := &apiServer{hub: hub}
	ctx, cancel := context.WithCancel(context.Background())
	r := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/nodes/n/machine-files/download?path=%2Ftmp%2Ftest.bin", nil).WithContext(ctx), principal{Role: "admin"})
	finished := make(chan struct{})
	go func() {
		a.streamAgentFile(httptest.NewRecorder(), r, "n", "", proto.ActionMachineFileChunk, "")
		close(finished)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("second chunk never started")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("browser cancellation left download waiting on Agent")
	}
}

// orderedWriter checks the chunks it receives without keeping them, and holds
// the write with the given index until release is closed.
type orderedWriter struct {
	header  http.Header
	status  int
	chunk   func(offset int64) []byte
	blockAt int
	release chan struct{}
	writes  int
	size    int64
	wrong   int
}

func (w *orderedWriter) Header() http.Header    { return w.header }
func (w *orderedWriter) WriteHeader(status int) { w.status = status }
func (w *orderedWriter) Write(data []byte) (int, error) {
	if w.writes == w.blockAt {
		<-w.release
	}
	if !bytes.Equal(data, w.chunk(w.size)) {
		w.wrong++
	}
	w.writes++
	w.size += int64(len(data))
	return len(data), nil
}

// Whether one chunk is late or the browser reads slowly, a download must keep a
// bounded number of chunks in memory, then finish with the original bytes.
func TestDownloadBuffersBoundedChunks(t *testing.T) {
	const chunks = downloadWindow + 72
	const size = int64(chunks*proto.MaxFileDownloadChunk - 100)
	chunkAt := func(offset int64) []byte {
		length := size - offset
		if length > proto.MaxFileDownloadChunk {
			length = proto.MaxFileDownloadChunk
		}
		index := offset / proto.MaxFileDownloadChunk
		return bytes.Repeat([]byte{byte(index), byte(index >> 8)}, int(length+1)/2)[:length]
	}
	for _, tc := range []struct {
		name         string
		stalledChunk int64
		blockedWrite int
	}{
		{"late chunk", 1, -1},
		{"slow browser", -1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
			conn := &agentConn{pending: map[string]chan *proto.Message{}}
			respond := func(message *proto.Message, offset int64) {
				data, _ := json.Marshal(proto.FileChunkResult{Data: chunkAt(offset), Size: size, Revision: "revision-1"})
				conn.pendingMu.Lock()
				waiter := conn.pending[message.ID]
				delete(conn.pending, message.ID)
				conn.pendingMu.Unlock()
				waiter <- &proto.Message{OK: true, Data: data}
			}
			var mu sync.Mutex
			requested := 0
			count := func() int { mu.Lock(); defer mu.Unlock(); return requested }
			stalled := make(chan *proto.Message, 1)
			conn.writeFn = func(message *proto.Message) error {
				var request proto.FileChunkPayload
				_ = json.Unmarshal(message.Payload, &request)
				if request.Offset > 0 {
					mu.Lock()
					requested++
					mu.Unlock()
				}
				if request.Offset == tc.stalledChunk*proto.MaxFileDownloadChunk {
					stalled <- message
				} else {
					respond(message, request.Offset)
				}
				return nil
			}
			hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", FileDownload: true}, conn: conn}
			a := &apiServer{hub: hub}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/nodes/n/machine-files/download?path=%2Ftmp%2Ftest.bin", nil).WithContext(ctx), principal{Role: "admin"})
			w := &orderedWriter{header: http.Header{}, status: http.StatusOK, chunk: chunkAt, blockAt: tc.blockedWrite, release: make(chan struct{})}
			finished := make(chan struct{})
			go func() { a.streamAgentFile(w, r, "n", "", proto.ActionMachineFileChunk, ""); close(finished) }()
			// Wait until the download stops asking for more chunks.
			deadline := time.Now().Add(30 * time.Second)
			got := -1
			for got != count() && time.Now().Before(deadline) {
				got = count()
				time.Sleep(500 * time.Millisecond)
			}
			if got > downloadWindow || (tc.stalledChunk >= 0 && got != downloadWindow) {
				t.Errorf("requested %d chunks while the writer waited, window %d", got, downloadWindow)
			}
			if tc.stalledChunk >= 0 {
				respond(<-stalled, tc.stalledChunk*proto.MaxFileDownloadChunk)
			}
			close(w.release)
			select {
			case <-finished:
			case <-time.After(30 * time.Second):
				t.Fatal("download did not finish")
			}
			if w.status != http.StatusOK || w.wrong != 0 || w.size != size || w.writes != chunks || count() != chunks-1 {
				t.Fatalf("download changed bytes: status=%d wrong=%d size=%d writes=%d requests=%d", w.status, w.wrong, w.size, w.writes, count())
			}
		})
	}
}
