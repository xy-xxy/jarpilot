package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// The bucket lets a quarter second through after a quiet spell, and queues
// the rest in order at the rate.
func TestRateLimiterQueuesAtTheRate(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newRateLimiter()
	l.now = func() time.Time { return now }
	l.setLimit(1 << 20)
	for i, want := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, 750 * time.Millisecond} {
		if got, _ := l.reserve(256 << 10); got != want {
			t.Fatalf("reservation %d waits %v, want %v", i, got, want)
		}
	}
	now = now.Add(10 * time.Second) // idle: only a quarter second's worth is saved up
	if got, _ := l.reserve(256 << 10); got != 0 {
		t.Fatalf("after a quiet spell the first quarter second waited %v", got)
	}
	if got, _ := l.reserve(256 << 10); got != 250*time.Millisecond {
		t.Fatalf("after the saved-up part: %v", got)
	}
	l.setLimit(0)
	if got, _ := l.reserve(100 << 20); got != 0 {
		t.Fatalf("no limit waited %v", got)
	}
}

// Raising or removing the limit frees the transfers waiting under the old
// one; a stop or a deadline that cannot be met gives the bytes back.
func TestRateLimiterChangeStopAndDeadline(t *testing.T) {
	l := newRateLimiter()
	l.setLimit(minTransferLimit)
	done := make(chan bool, 1)
	go func() { done <- l.wait(nil, 10<<20) }() // 100 seconds at this rate
	time.Sleep(100 * time.Millisecond)
	started := time.Now()
	l.setLimit(0)
	select {
	case ok := <-done:
		if !ok || time.Since(started) > time.Second {
			t.Fatalf("waiter after the limit was removed: %v after %v", ok, time.Since(started))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("removing the limit did not free the waiting transfer")
	}

	l.setLimit(minTransferLimit)
	stop := make(chan struct{})
	go func() { done <- l.wait(stop, 1<<20) }()
	time.Sleep(50 * time.Millisecond)
	close(stop)
	if ok := <-done; ok {
		t.Fatal("a stopped wait reported the bytes as sent")
	}
	if ok := l.waitUntil(nil, 1<<20, time.Now().Add(time.Second)); ok {
		t.Fatal("bytes that could not go before the deadline were reported as sent")
	}
	// Both were given back: the next small piece waits only for itself
	// (16 KiB at 100 KiB/s), not behind 2 MiB that never went (20 seconds).
	if delay, _ := l.reserve(16 << 10); delay > 300*time.Millisecond {
		t.Fatalf("stopped and late reservations were not given back: next waits %v", delay)
	}
}

func TestTransferLimitSettingsPermissionsAndPersistence(t *testing.T) {
	h, _ := newRolesTestServer(t, nil, map[string]string{"u-op": "operator", "u-view": "viewer"})
	put := func(user, password, body string) *httptest.ResponseRecorder {
		return basicRequest(t, h, http.MethodPut, "/api/server/transfer-limit", user, password, []byte(body))
	}
	if w := put("u-op", rolesTestPassword, `{"upload_bytes_per_second":1048576,"send_bytes_per_second":0}`); w.Code != http.StatusForbidden {
		t.Fatalf("operator changed the limits: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{
		`{"upload_bytes_per_second":50000,"send_bytes_per_second":0}`,
		`{"upload_bytes_per_second":0,"send_bytes_per_second":-1}`,
		`{"upload_bytes_per_second":0,"send_bytes_per_second":` + strconv.FormatInt(maxTransferLimit+1, 10) + `}`,
		`{"upload_bytes_per_second":1048576,"send_bytes_per_second":0,"extra":1}`,
		`{"upload_bytes_per_second":"5"}`,
	} {
		if w := put("admin", "initial-admin-password", body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s accepted: %d %s", body, w.Code, w.Body.String())
		}
	}
	w := put("admin", "initial-admin-password", `{"upload_bytes_per_second":5242880,"send_bytes_per_second":2097152}`)
	if w.Code != http.StatusOK {
		t.Fatalf("admin save: %d %s", w.Code, w.Body.String())
	}
	var saved transferLimitSettings
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved != (transferLimitSettings{Upload: 5 << 20, Send: 2 << 20}) {
		t.Fatalf("saved %+v %v", saved, err)
	}
	// Every signed-in account reads them, from the setting and the Server info.
	if w := basicRequest(t, h, http.MethodGet, "/api/server/transfer-limit", "u-view", rolesTestPassword, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"send_bytes_per_second":2097152`) {
		t.Fatalf("viewer read: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, h, http.MethodGet, "/api/server/info", "u-view", rolesTestPassword, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"transfer_limit":{"upload_bytes_per_second":5242880,"send_bytes_per_second":2097152}`) {
		t.Fatalf("server info: %d %s", w.Code, w.Body.String())
	}
	// The change is in the operation record, readably.
	if w := basicRequest(t, h, http.MethodGet, "/api/audit", "admin", "initial-admin-password", nil); !strings.Contains(w.Body.String(), "上传到控制端 5 MB/s，控制端发出 2 MB/s") {
		t.Fatalf("operation record: %s", w.Body.String())
	}
	for bytes, want := range map[int64]string{0: "不限速", 104858: "0.1 MB/s", 104857: "0.1 MB/s", 1572864: "1.5 MB/s", 5 << 20: "5 MB/s", 10 << 30: "10240 MB/s"} {
		if got := transferRateText(bytes); got != want {
			t.Fatalf("%d bytes/s reads %q, want %q", bytes, got, want)
		}
	}
	api := h.(*handlerWithConsoles).consoles.api
	if api.transfer.upload.limit() != 5<<20 || api.transfer.send.limit() != 2<<20 || api.hub.fileSendLimit.Load() != api.transfer.send {
		t.Fatal("the saved limits are not the ones in force")
	}
	// A restart reads them back; a broken file means no limit, not a refusal to start.
	if reloaded := newTransferLimits(api.paths.Base); reloaded.settings() != saved || reloaded.send.limit() != 2<<20 {
		t.Fatalf("reloaded %+v", reloaded.settings())
	}
	for _, broken := range []string{`{`, `{"upload_bytes_per_second":10}`} {
		if err := os.WriteFile(filepath.Join(api.paths.Base, transferLimitFileName), []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		if reloaded := newTransferLimits(api.paths.Base); reloaded.settings() != (transferLimitSettings{}) || reloaded.upload.limit() != 0 {
			t.Fatalf("%s loaded as %+v", broken, reloaded.settings())
		}
	}
}

// An upload arriving at the Server is read no faster than the upload limit,
// whoever sends it, and the browser is told the limit to pace itself.
func TestUploadsAreReadAtTheUploadLimit(t *testing.T) {
	h, _ := newRolesTestServer(t, nil, nil)
	api := h.(*handlerWithConsoles).consoles.api
	if err := api.transfer.save(transferLimitSettings{Upload: 256 << 10}); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"size": stagedChunkSize, "filename": "agent.bin", "fields": map[string]string{"targets": "n1"}})
	w := basicRequest(t, h, http.MethodPost, "/api/agents/upgrade?upload_stage=init", "admin", "initial-admin-password", meta)
	var created struct {
		UploadID  string `json:"upload_id"`
		RateLimit int64  `json:"rate_limit"`
	}
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &created) != nil || created.RateLimit != 256<<10 {
		t.Fatalf("init: %d %s", w.Code, w.Body.String())
	}
	r := httptest.NewRequest(http.MethodPost, "http://parent.example/api/agents/upgrade?upload_stage=chunk", bytes.NewReader(make([]byte, stagedChunkSize)))
	r.SetBasicAuth("admin", "initial-admin-password")
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Header.Set("X-JarPilot-Upload-ID", created.UploadID)
	r.Header.Set("X-JarPilot-Chunk-Index", "0")
	started := time.Now()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	// 512 KiB at 256 KiB/s, of which a quarter second goes at once.
	if elapsed := time.Since(started); w.Code != http.StatusOK || elapsed < 1500*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("chunk: %d %s after %v", w.Code, w.Body.String(), elapsed)
	}
	// Without a limit it goes at once.
	if err := api.transfer.save(transferLimitSettings{}); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest(http.MethodPost, "http://parent.example/api/agents/upgrade?upload_stage=chunk", bytes.NewReader(make([]byte, stagedChunkSize)))
	r.SetBasicAuth("admin", "initial-admin-password")
	r.Header.Set("X-JarPilot-Upload-ID", created.UploadID)
	r.Header.Set("X-JarPilot-Chunk-Index", "0")
	started = time.Now()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if elapsed := time.Since(started); w.Code != http.StatusOK || elapsed > time.Second {
		t.Fatalf("unlimited chunk: %d after %v", w.Code, elapsed)
	}
}

// File chunks go to Agents no faster than the send limit, counted as they go
// on the line (encoded), while the Agent's other replies are not held up.
func TestFileChunksToAgentsKeepToTheSendLimit(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	h := NewHub("t", paths.NodesFile())
	limit := newRateLimiter()
	limit.setLimit(512 << 10)
	h.setFileSendLimit(limit)
	const chunks = 6
	data := bytes.Repeat([]byte{7}, chunks*proto.FileChunkSize)
	if err := os.WriteFile(filepath.Join(paths.UploadsDir(), "0123456789abcdef.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var sent []time.Time
	var wire int
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		if m.Type == proto.TypeFileResponse {
			encoded, _ := json.Marshal(m)
			mu.Lock()
			sent = append(sent, time.Now())
			wire += len(encoded)
			mu.Unlock()
		}
		return nil
	}
	id, cleanup, err := conn.allowFile(paths.UploadsDir(), "0123456789abcdef.bin", int64(len(data)), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	reply := make(chan *proto.Message, 1)
	conn.pending["call-1"] = reply
	messages := make(chan *proto.Message, chunks+1)
	for i := 0; i < chunks; i++ {
		payload, _ := json.Marshal(proto.FileChunkRequest{TransferID: id, FileID: "0123456789abcdef.bin", Offset: int64(i * proto.FileChunkSize)})
		messages <- &proto.Message{Type: proto.TypeFileRequest, ID: "chunk-" + strconv.Itoa(i), Payload: payload}
	}
	messages <- &proto.Message{Type: proto.TypeResp, ID: "call-1", OK: true}
	started := time.Now()
	done := make(chan struct{})
	go func() {
		h.dispatchLoop("n", conn, func() (*proto.Message, error) {
			m, ok := <-messages
			if !ok {
				return nil, io.EOF
			}
			return m, nil
		})
		close(done)
	}()
	select {
	case <-reply:
		if time.Since(started) > time.Second {
			t.Fatal("a reply waited behind the limited chunks")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the reply waited behind the limited chunks")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n == chunks {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d chunks sent", n, chunks)
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	elapsed, bytesOnLine := sent[len(sent)-1].Sub(started), wire
	mu.Unlock()
	// The encoded chunks are about 2 MiB; a quarter second's worth goes at once.
	want := time.Duration(float64(bytesOnLine-128<<10) / float64(512<<10) * float64(time.Second))
	if elapsed < want-300*time.Millisecond || elapsed > want+2*time.Second {
		t.Fatalf("%d bytes on the line took %v at 512 KiB/s, want about %v", bytesOnLine, elapsed, want)
	}
	close(messages)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch did not end")
	}
}

// When the connection ends, chunks waiting for the limit are dropped at once
// instead of keeping the connection's cleanup waiting.
func TestFileChunksWaitingForTheLimitEndWithTheConnection(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	h := NewHub("t", paths.NodesFile())
	limit := newRateLimiter()
	limit.setLimit(minTransferLimit)
	h.setFileSendLimit(limit)
	data := make([]byte, 8*proto.FileChunkSize)
	if err := os.WriteFile(filepath.Join(paths.UploadsDir(), "0123456789abcdef.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}, writeFn: func(*proto.Message) error { return nil }}
	id, cleanup, err := conn.allowFile(paths.UploadsDir(), "0123456789abcdef.bin", int64(len(data)), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	messages := make(chan *proto.Message, 8)
	for i := 0; i < 8; i++ {
		payload, _ := json.Marshal(proto.FileChunkRequest{TransferID: id, FileID: "0123456789abcdef.bin", Offset: int64(i * proto.FileChunkSize)})
		messages <- &proto.Message{Type: proto.TypeFileRequest, ID: "chunk-" + strconv.Itoa(i), Payload: payload}
	}
	done := make(chan struct{})
	go func() {
		h.dispatchLoop("n", conn, func() (*proto.Message, error) {
			m, ok := <-messages
			if !ok {
				return nil, io.EOF
			}
			return m, nil
		})
		close(done)
	}()
	time.Sleep(200 * time.Millisecond)
	close(messages) // about 25 seconds of chunks still waiting
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the connection's cleanup waited for the limited chunks")
	}
}

// Older Agents download over HTTP; the send limit paces that too.
func TestOldAgentDownloadKeepsToTheSendLimit(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{paths: paths, cfg: &Config{Token: "agent-token"}, transfer: newTransferLimits(paths.Base)}
	if err := a.transfer.save(transferLimitSettings{Send: 256 << 10}); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{1}, 512<<10)
	if err := os.WriteFile(filepath.Join(paths.UploadsDir(), "0123456789abcdef.jar"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/files/0123456789abcdef.jar", nil)
	r.Header.Set("X-JarPilot-Token", "agent-token")
	w := httptest.NewRecorder()
	started := time.Now()
	a.handleFileDownload(w, r)
	if elapsed := time.Since(started); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), data) || elapsed < 1500*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("download: %d, %d bytes after %v", w.Code, w.Body.Len(), elapsed)
	}
}

// Files forwarded to a child Server keep to this Server's send limit.
func TestChildForwardingKeepsToTheSendLimit(t *testing.T) {
	child := newChildFixture(t)
	parent, _, parentPaths := newTestController(t, "parent-admin-password")
	state, err := parent.children.newState(childServerConfig{ID: "a1b2c3d4", Name: "c", URL: child.srv.URL, Username: "admin", Password: "child-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.transfer.save(transferLimitSettings{Send: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{3}, 4*stagedChunkSize)
	path := filepath.Join(parentPaths.UploadsDir(), "0123456789abcdef.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://parent.example/api/nodes/a1b2c3d4~n1/agent", nil)
	started := time.Now()
	uploadID, err := parent.sendFileToChild(r, state, "/api/nodes/n1/agent", "0123456789abcdef.bin", path, int64(len(data)), map[string]string{"filename": "jarpilot-agent"})
	if err != nil {
		t.Fatal(err)
	}
	// 2 MiB at 1 MiB/s, of which a quarter second goes at once.
	if elapsed := time.Since(started); elapsed < 1500*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("2 MiB forwarded in %v at 1 MiB/s", elapsed)
	}
	if got, err := os.ReadFile(filepath.Join(child.paths.UploadsDir(), uploadID)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("forwarded file differs: %v", err)
	}
}
