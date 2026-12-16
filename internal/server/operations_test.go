package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestOperationTrackerUploadProgressAndFinish(t *testing.T) {
	tracker := newOperationTracker()
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar", strings.NewReader("upload"))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	r, id := tracker.begin(r, principal{Username: "operator-a", Role: "operator"}, "192.0.2.1")
	body := &operationReadCloser{ReadCloser: io.NopCloser(bytes.NewBufferString("upload")), tracker: tracker, id: id}
	if _, err := io.ReadAll(body); err != nil {
		t.Fatal(err)
	}
	tracker.update(r, "正在执行", 1, 2)
	view := tracker.snapshot()
	if len(view) != 1 || view[0].Username != "operator-a" || view[0].UploadBytes != 6 || view[0].UploadTotal != 6 || view[0].Current != 1 || view[0].Total != 2 {
		t.Fatalf("progress metadata lost: %+v", view)
	}
	if got := tracker.others(r); len(got) != 0 {
		t.Fatalf("operation counted itself: %+v", got)
	}
	tracker.finish(id)
	if len(tracker.snapshot()) != 0 {
		t.Fatal("finished operation remained active")
	}
}

func TestOperationTransferProgressAndOwnVisibility(t *testing.T) {
	tracker := newOperationTracker()
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar", nil)
	r.Header.Set("X-JarPilot-Client-Operation", "browser123")
	r, id := tracker.begin(r, principal{Username: "developer-a", Role: "developer"}, "192.0.2.1")
	tracker.registerFile(r, "file-1")
	tracker.update(r, "正在部署 JAR", 0, 2)
	tracker.startFileTransfer("file-1", "node-a", 100)
	tracker.estimateFileWorkers("file-1", "0.62.6", 100)
	if estimated := tracker.snapshot()[0]; estimated.TransferWorkers != 1 || !estimated.TransferWorkersEstimated {
		t.Fatalf("old Agent worker estimate missing: %+v", estimated)
	}
	tracker.fileWorkers("file-1", 5)
	tracker.fileProgress("file-1", 40)
	tracker.fileProgress("file-1", 20)
	got := tracker.ownSnapshot(principal{Username: "developer-a", Role: "developer"}, "browser123")
	if len(got) != 1 || got[0].TransferBytes != 40 || got[0].TransferTotal != 100 || got[0].TransferNode != "node-a" || got[0].TransferWorkers != 5 || got[0].TransferWorkersEstimated || got[0].ClientID != "browser123" {
		t.Fatalf("transfer progress lost: %+v", got)
	}
	if len(tracker.ownSnapshot(principal{Username: "other", Role: "developer"}, "browser123")) != 0 || len(tracker.ownSnapshot(principal{Username: "developer-a", Role: "developer"}, "other-client")) != 0 {
		t.Fatal("operation progress leaked to another account or browser upload")
	}
	tracker.fileProgress("file-1", 120)
	if tracker.snapshot()[0].TransferBytes != 100 {
		t.Fatal("transfer exceeded file size")
	}
	tracker.update(r, "已处理 JAR：node-a", 1, 2)
	if tracker.snapshot()[0].TransferTotal != 0 {
		t.Fatal("completed target progress did not reset")
	}
	tracker.startFileTransfer("file-1", "node-b", 100)
	if tracker.snapshot()[0].TransferBytes != 0 {
		t.Fatal("next target inherited old bytes")
	}
	tracker.finish(id)
	tracker.fileProgress("file-1", 100)
	if len(tracker.snapshot()) != 0 {
		t.Fatal("completed transfer remained active")
	}
}

func TestEstimateFileWorkersForOldAgent(t *testing.T) {
	for _, tc := range []struct {
		version string
		want    int
	}{
		{"0.62.3", 1}, {"0.62.6", 3}, {"0.62.9", 5}, {"0.62.10", 5},
	} {
		tracker := newOperationTracker()
		r, _ := tracker.begin(httptest.NewRequest(http.MethodPost, "/upload", nil), principal{Username: "admin"}, "127.0.0.1")
		tracker.registerFile(r, "file")
		tracker.startFileTransfer("file", "node", 26<<20)
		tracker.estimateFileWorkers("file", tc.version, 26<<20)
		got := tracker.snapshot()[0]
		if got.TransferWorkers != tc.want || !got.TransferWorkersEstimated {
			t.Errorf("%s: workers=%d estimated=%v, want %d", tc.version, got.TransferWorkers, got.TransferWorkersEstimated, tc.want)
		}
	}
}

func TestReverseFileDownloadReportsTransferBytes(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	fileID := "0123456789abcdef.bin"
	data := bytes.Repeat([]byte("x"), 200000)
	if err := os.WriteFile(filepath.Join(paths.UploadsDir(), fileID), data, 0o600); err != nil {
		t.Fatal(err)
	}
	tracker := newOperationTracker()
	r, operation := tracker.begin(httptest.NewRequest(http.MethodPost, "/api/nodes/n/jdks", nil), principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	tracker.registerFile(r, fileID)
	tracker.startFileTransfer(fileID, "node-a", int64(len(data)))
	a := &apiServer{paths: paths, cfg: &Config{Token: "shared-secret"}, operations: tracker}
	get := httptest.NewRequest(http.MethodGet, "/api/files/"+fileID, nil)
	get.Header.Set("X-JarPilot-Token", "shared-secret")
	w := httptest.NewRecorder()
	a.handleFileDownload(w, get)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), data) || tracker.snapshot()[0].TransferBytes != int64(len(data)) {
		t.Fatalf("reverse download progress: HTTP %d, bytes=%d", w.Code, tracker.snapshot()[0].TransferBytes)
	}
	tracker.finish(operation)
}

func TestOwnOperationProgressAvailableToDeveloperOnly(t *testing.T) {
	tracker := newOperationTracker()
	p := principal{Username: "developer-a", Role: "developer"}
	r, id := tracker.begin(httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar", nil), p, "127.0.0.1")
	tracker.update(r, "正在部署", 0, 1)
	a := &apiServer{cfg: &Config{}, operations: tracker}
	for _, tc := range []struct {
		who  principal
		want int
	}{{p, 1}, {principal{Username: "developer-b", Role: "developer"}, 0}} {
		get := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/operations/mine", nil), tc.who)
		w := httptest.NewRecorder()
		a.handleOwnOperations(w, get)
		var body struct {
			Active []OperationView `json:"active"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Active) != tc.want {
			t.Fatalf("own progress HTTP %d for %s: %s", w.Code, tc.who.Username, w.Body.String())
		}
	}
	tracker.finish(id)
}

func TestOperationCancelStopsAtSafeBoundary(t *testing.T) {
	tracker := newOperationTracker()
	r := httptest.NewRequest(http.MethodPost, "/api/agents/upgrade", strings.NewReader("upload"))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	r, id := tracker.begin(r, principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	if err := tracker.cancel(id); err != nil {
		t.Fatal(err)
	}
	if tracker.completeUpload(r, "uploaded") {
		t.Fatal("cancelled upload advanced to remote step")
	}
	if got := tracker.snapshot(); len(got) != 1 || !got[0].CancelRequested || !got[0].Cancellable {
		t.Fatalf("cancellation state: %+v", got)
	}
	tracker.finish(id)
	if err := tracker.cancel(id); err == nil {
		t.Fatal("completed operation could be cancelled")
	}

	r, id = tracker.begin(r, principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	if !tracker.completeUpload(r, "uploaded") {
		t.Fatal("clean upload failed")
	}
	if !tracker.startBatchStep(r, false) {
		t.Fatal("first step refused")
	}
	if err := tracker.cancel(id); err != nil {
		t.Fatal(err)
	}
	if tracker.startBatchStep(r, true) {
		t.Fatal("next node started after cancellation")
	}
	tracker.finish(id)

	r, id = tracker.begin(r, principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	if !tracker.completeUpload(r, "uploaded") || !tracker.startBatchStep(r, true) {
		t.Fatal("final step failed")
	}
	if err := tracker.cancel(id); err == nil {
		t.Fatal("final dispatched step reported cancellable")
	}
	tracker.registerFile(r, "transfer-1")
	tracker.startFileTransfer("transfer-1", "node-a", 100)
	called := false
	if !tracker.setFileCancel("transfer-1", func() { called = true }) {
		t.Fatal("active transfer could not become cancellable")
	}
	if err := tracker.cancel(id); err != nil || !called {
		t.Fatalf("transfer cancellation failed: %v, called=%v", err, called)
	}
	tracker.finish(id)
}

func TestOwnUploaderCanCancelOnlyItsTransfer(t *testing.T) {
	tracker := newOperationTracker()
	p := principal{Username: "developer-a", Role: "developer"}
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/file", nil)
	r.Header.Set("X-JarPilot-Client-Operation", "browser-1")
	r, id := tracker.begin(r, p, "127.0.0.1")
	tracker.registerFile(r, "file-1")
	tracker.startFileTransfer("file-1", "node-a", 100)
	called := false
	if !tracker.setFileCancel("file-1", func() { called = true }) {
		t.Fatal("transfer not cancellable")
	}
	a := &apiServer{operations: tracker}
	cancel := func(who principal, clientID string) int {
		body := fmt.Sprintf(`{"operation_id":%q,"client_id":%q}`, id, clientID)
		request := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/operations/mine/cancel", strings.NewReader(body)), who)
		response := httptest.NewRecorder()
		a.handleOwnOperationCancel(response, request)
		return response.Code
	}
	if got := cancel(principal{Username: "other", Role: "developer"}, "browser-1"); got != http.StatusNotFound {
		t.Fatalf("other user cancelled: %d", got)
	}
	if got := cancel(p, "other-browser"); got != http.StatusNotFound {
		t.Fatalf("other browser cancelled: %d", got)
	}
	if got := cancel(p, "browser-1"); got != http.StatusAccepted || !called {
		t.Fatalf("owner cancel: %d, called=%v", got, called)
	}
	if got := cancel(p, "browser-1"); got != http.StatusConflict {
		t.Fatalf("duplicate cancel: %d", got)
	}
}

func TestCancelledUploadRemovesTemporaryFile(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	tracker := newOperationTracker()
	a := &apiServer{paths: paths, operations: tracker}
	reader, writer := io.Pipe()
	multipartWriter := multipart.NewWriter(writer)
	r := httptest.NewRequest(http.MethodPost, "/api/agents/upgrade", reader)
	r.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	r, id := tracker.begin(r, principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	r.Body = &operationReadCloser{ReadCloser: r.Body, tracker: tracker, id: id}
	tracker.setUploadBody(id, r.Body)
	wrote := make(chan struct{})
	go func() {
		part, err := multipartWriter.CreateFormFile("file", "agent.bin")
		if err == nil {
			_, err = part.Write([]byte("partial upload"))
		}
		close(wrote)
		if err != nil {
			_ = writer.CloseWithError(err)
		}
	}()
	done := make(chan error, 1)
	go func() { _, _, _, _, err := a.receiveUpload(httptest.NewRecorder(), r, ".bin"); done <- err }()
	<-wrote
	if err := tracker.cancel(id); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != errOperationCancelled {
		t.Fatalf("upload returned %v", err)
	}
	files, err := os.ReadDir(paths.UploadsDir())
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary upload remained: %v %v", files, err)
	}
	tracker.finish(id)
}

func TestAdminSeesConcurrentOperationAndUpgradeIsDeferred(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("tok", paths.NodesFile())
	started, release := make(chan struct{}), make(chan struct{})
	conn := &agentConn{pending: make(map[string]chan *proto.Message)}
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionStart {
			close(started)
			<-release
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		data := json.RawMessage(`{"result":"ok"}`)
		if m.Action == proto.ActionList {
			data = json.RawMessage(`[]`)
		}
		ch <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n"}, conn: conn}
	h := NewHandler(hub, &Config{UIPassword: "admin-secret", ViewerPassword: "viewer-secret"}, paths, nil)
	request := func(method, path, pass string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.SetBasicAuth("admin", pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(http.MethodPost, "/api/nodes/n/services/app/start", "admin-secret") }()
	<-started
	if got := request(http.MethodGet, "/api/operations", "viewer-secret"); got.Code != http.StatusForbidden {
		t.Fatalf("viewer read task list: %d", got.Code)
	}
	view := request(http.MethodGet, "/api/operations", "admin-secret")
	var state struct {
		Active []OperationView `json:"active"`
	}
	if view.Code != http.StatusOK || json.Unmarshal(view.Body.Bytes(), &state) != nil || len(state.Active) != 1 || state.Active[0].Path != "/api/nodes/n/services/app/start" {
		t.Fatalf("active operation missing: %d %s", view.Code, view.Body.String())
	}
	path := "/api/operations/" + state.Active[0].ID + "/cancel"
	if got := request(http.MethodPost, path, "viewer-secret"); got.Code != http.StatusForbidden {
		t.Fatalf("viewer cancelled task: %d", got.Code)
	}
	if got := request(http.MethodPost, path, "admin-secret"); got.Code != http.StatusConflict {
		t.Fatalf("dispatched step reported cancellable: %d %s", got.Code, got.Body.String())
	}
	if got := request(http.MethodPost, "/api/server/upgrade", "admin-secret"); got.Code != http.StatusConflict {
		t.Fatalf("upgrade began with an active operation: %d %s", got.Code, got.Body.String())
	}
	close(release)
	if got := <-done; got.Code != http.StatusOK {
		t.Fatalf("service operation failed: %d %s", got.Code, got.Body.String())
	}
	view = request(http.MethodGet, "/api/operations", "admin-secret")
	var finished struct {
		Active []OperationView `json:"active"`
		Recent []AuditEntry    `json:"recent"`
	}
	if err := json.Unmarshal(view.Body.Bytes(), &finished); err != nil || len(finished.Active) != 0 {
		t.Fatalf("completed operation remained active: %s %v", view.Body.String(), err)
	}
	found := false
	for _, entry := range finished.Recent {
		if entry.Path == "/api/nodes/n/services/app/start" && entry.Username == "admin" && entry.Status == http.StatusOK {
			found = true
		}
	}
	if !found {
		t.Fatalf("completed operation missing from audit: %+v", finished.Recent)
	}
}

func TestDeveloperCanCancelOwnUploadThroughAuthenticatedRoute(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "admin-password-123", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("dev", "developer", "developer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("dev", true, nil); err != nil {
		t.Fatal(err)
	}
	handler := newHandler(NewHub(cfg.Token, paths.NodesFile()), cfg, paths, nil, accounts)
	tracker := handler.(*handlerWithConsoles).consoles.api.getOperations()
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/file", nil)
	r.Header.Set("X-JarPilot-Client-Operation", "browser-123")
	r, id := tracker.begin(r, principal{Username: "dev", Role: "developer"}, "127.0.0.1")
	tracker.registerFile(r, "file-1")
	tracker.startFileTransfer("file-1", "node-a", 100)
	called := false
	tracker.setFileCancel("file-1", func() { called = true })
	request := httptest.NewRequest(http.MethodPost, "http://console.example/api/operations/mine/cancel", strings.NewReader(fmt.Sprintf(`{"operation_id":%q,"client_id":"browser-123"}`, id)))
	request.SetBasicAuth("dev", "developer-password-123")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || !called {
		t.Fatalf("own upload cancellation denied: %d %s", response.Code, response.Body.String())
	}
}

// pausableTransfer begins an upload operation whose file is on its way to a
// machine, as callFile leaves it.
func pausableTransfer(t *testing.T, tracker *OperationTracker, fileID string, current, total int) (*http.Request, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar", nil)
	r.Header.Set("X-JarPilot-Client-Operation", "browser-1")
	r, id := tracker.begin(r, principal{Username: "developer-a", Role: "developer"}, "127.0.0.1")
	if !tracker.completeUpload(r, "uploaded") {
		t.Fatal("upload refused")
	}
	tracker.registerFile(r, fileID)
	if total > 0 {
		if !tracker.startBatchStep(r, current+1 == total) {
			t.Fatal("batch step refused")
		}
		tracker.update(r, "正在部署 JAR", current, total)
	}
	tracker.startFileTransfer(fileID, "node-a", 100)
	if !tracker.setFileCancel(fileID, func() {}) {
		t.Fatal("transfer not cancellable")
	}
	return r, id
}

func operationState(t *testing.T, tracker *OperationTracker, id string) OperationView {
	t.Helper()
	for _, item := range tracker.snapshot() {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("operation %s is gone", id)
	return OperationView{}
}

// stillWaiting fails when done yields something although it should wait.
func stillWaiting(t *testing.T, done <-chan bool, what string) {
	t.Helper()
	select {
	case got := <-done:
		t.Fatalf("%s did not wait for the pause to end: %v", what, got)
	case <-time.After(60 * time.Millisecond):
	}
}

func waitResult(t *testing.T, done <-chan bool, want bool, what string) {
	t.Helper()
	select {
	case got := <-done:
		if got != want {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s still waits", what)
	}
}

// One machine: its file can be held while bytes are on their way, and not any
// more once the machine has all of them and goes on by itself.
func TestOperationPauseWhileOneFileIsOnItsWay(t *testing.T) {
	tracker := newOperationTracker()
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar", nil)
	r, early := tracker.begin(r, principal{Username: "developer-a", Role: "developer"}, "127.0.0.1")
	if !tracker.completeUpload(r, "uploaded") {
		t.Fatal("upload refused")
	}
	if err := tracker.setPaused(early, true); err == nil || operationState(t, tracker, early).Pausable {
		t.Fatalf("paused before any file was on its way: %v", err)
	}
	if err := tracker.setPaused("999", true); err == nil {
		t.Fatal("unknown operation paused")
	}

	_, id := pausableTransfer(t, tracker, "file-1", 0, 0)
	var changes []bool
	tracker.setFilePause("file-1", func(paused bool) { changes = append(changes, paused) })
	if state := operationState(t, tracker, id); !state.Pausable || !state.Cancellable || state.Paused {
		t.Fatalf("file on its way: %+v", state)
	}
	for i := 0; i < 2; i++ { // asking again for the same state is no error
		if err := tracker.setPaused(id, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, state := range []OperationView{operationState(t, tracker, id), tracker.ownSnapshot(principal{Username: "developer-a", Role: "developer"}, "browser-1")[0]} {
		if !state.Paused || !state.Pausable || state.pauseCh != nil || state.onPauseChange != nil || state.cancelTransfer != nil || state.body != nil {
			t.Fatalf("paused state: %+v", state)
		}
	}
	done := make(chan bool, 1)
	go func() { done <- tracker.waitFileUnpaused(context.Background(), "file-1") }()
	stillWaiting(t, done, "the next piece of the file")
	gone, leave := context.WithCancel(context.Background())
	other := make(chan bool, 1)
	go func() { other <- tracker.waitFileUnpaused(gone, "file-1") }()
	leave()
	waitResult(t, other, false, "a wait whose request ended")
	if resumed, paused := tracker.filePause("file-1"); resumed == nil || paused < 50*time.Millisecond {
		t.Fatalf("pause going on: %v %v", resumed, paused)
	}
	if err := tracker.setPaused(id, false); err != nil {
		t.Fatal(err)
	}
	waitResult(t, done, true, "the next piece of the file")
	resumed, paused := tracker.filePause("file-1")
	time.Sleep(20 * time.Millisecond)
	if _, later := tracker.filePause("file-1"); resumed != nil || paused < 50*time.Millisecond || later != paused {
		t.Fatalf("time spent paused goes on after continuing: %v then %v", paused, later)
	}
	if len(changes) != 2 || !changes[0] || changes[1] {
		t.Fatalf("pause changes reported: %v", changes)
	}

	// The last piece got through just as the transfer was paused: nothing is
	// left to hold back, and the machine goes on.
	if err := tracker.setPaused(id, true); err != nil {
		t.Fatal(err)
	}
	go func() { done <- tracker.waitFileUnpaused(context.Background(), "file-1") }()
	stillWaiting(t, done, "a duplicate request")
	tracker.fileProgress("file-1", 100)
	waitResult(t, done, true, "a duplicate request")
	if state := operationState(t, tracker, id); state.Pausable || state.Paused || state.Cancellable {
		t.Fatalf("after the last byte: %+v", state)
	}
	if err := tracker.setPaused(id, true); err == nil {
		t.Fatal("paused while the machine deploys the file")
	}
	if err := tracker.setPaused(id, false); err != nil {
		t.Fatalf("continuing what is not paused: %v", err)
	}
	// The pause of a transfer that failed half way ends with it too.
	_, failed := pausableTransfer(t, tracker, "file-2", 0, 0)
	if err := tracker.setPaused(failed, true); err != nil {
		t.Fatal(err)
	}
	go func() { done <- tracker.waitFileUnpaused(context.Background(), "file-2") }()
	stillWaiting(t, done, "a failing transfer")
	tracker.finish(failed)
	waitResult(t, done, true, "a transfer whose operation ended")
}

// Several machines: while one deploys what it has received, pausing holds
// back the next one; on the last machine only its own file can be held.
func TestOperationPauseHoldsTheNextMachineOfABatch(t *testing.T) {
	tracker := newOperationTracker()
	r, id := pausableTransfer(t, tracker, "file-1", 0, 2)
	tracker.fileProgress("file-1", 100)
	if state := operationState(t, tracker, id); !state.Pausable || !state.Cancellable {
		t.Fatalf("first of two machines deploying: %+v", state)
	}
	if err := tracker.setPaused(id, true); err != nil {
		t.Fatal(err)
	}
	tracker.finishFileTransfer("file-1")
	tracker.update(r, "已处理 JAR：node-a", 1, 2)
	if state := operationState(t, tracker, id); !state.Paused || !state.Pausable || state.TransferTotal != 0 {
		t.Fatalf("between two machines: %+v", state)
	}
	step := make(chan bool, 1)
	go func() { step <- tracker.startBatchStep(r, true) }()
	stillWaiting(t, step, "the second machine")
	if err := tracker.setPaused(id, false); err != nil {
		t.Fatal(err)
	}
	waitResult(t, step, true, "the second machine")
	if state := operationState(t, tracker, id); state.Pausable || state.Cancellable {
		t.Fatalf("last machine before its file is on its way: %+v", state)
	}
	tracker.update(r, "正在部署 JAR", 1, 2)
	tracker.startFileTransfer("file-1", "node-b", 100)
	if !tracker.setFileCancel("file-1", func() {}) {
		t.Fatal("transfer to the last machine not cancellable")
	}
	if state := operationState(t, tracker, id); !state.Pausable || !state.Cancellable {
		t.Fatalf("file on its way to the last machine: %+v", state)
	}
	tracker.fileProgress("file-1", 100)
	if state := operationState(t, tracker, id); state.Pausable || state.Cancellable {
		t.Fatalf("last machine deploying: %+v", state)
	}
	tracker.finish(id)

	// Ended while the first machine deploys: it finishes, the next never starts.
	r, id = pausableTransfer(t, tracker, "file-1", 0, 2)
	tracker.fileProgress("file-1", 100)
	if err := tracker.cancel(id); err != nil {
		t.Fatalf("batch could not be ended between machines: %v", err)
	}
	if tracker.startBatchStep(r, true) {
		t.Fatal("next machine started after the batch was ended")
	}
}

// Ending a paused operation wakes everything that waits for it at once.
func TestCancelWhilePausedWakesEveryWaiter(t *testing.T) {
	tracker := newOperationTracker()
	r, id := pausableTransfer(t, tracker, "file-1", 0, 3)
	revoked := make(chan struct{})
	tracker.setFileCancel("file-1", func() { close(revoked) })
	if err := tracker.setPaused(id, true); err != nil {
		t.Fatal(err)
	}
	piece, step := make(chan bool, 1), make(chan bool, 1)
	go func() { piece <- tracker.waitFileUnpaused(context.Background(), "file-1") }()
	go func() { step <- tracker.startBatchStep(r, false) }()
	stillWaiting(t, piece, "the next piece of the file")
	stillWaiting(t, step, "the next machine")
	if err := tracker.cancel(id); err != nil {
		t.Fatal(err)
	}
	waitResult(t, piece, false, "the next piece of the file")
	waitResult(t, step, false, "the next machine")
	select {
	case <-revoked:
	case <-time.After(time.Second):
		t.Fatal("the file's grant was not revoked")
	}
	if state := operationState(t, tracker, id); state.Paused || state.Pausable || !state.CancelRequested {
		t.Fatalf("ended operation: %+v", state)
	}
	for _, paused := range []bool{true, false} {
		if err := tracker.setPaused(id, paused); err == nil {
			t.Fatalf("setPaused(%v) after ending the operation succeeded", paused)
		}
	}
}

func TestOwnUploaderCanPauseOnlyItsTransfer(t *testing.T) {
	tracker := newOperationTracker()
	p := principal{Username: "developer-a", Role: "developer"}
	_, id := pausableTransfer(t, tracker, "file-1", 0, 0)
	a := &apiServer{operations: tracker}
	send := func(method string, who principal, body string) *httptest.ResponseRecorder {
		request := withPrincipal(httptest.NewRequest(method, "/api/operations/mine/pause", strings.NewReader(body)), who)
		response := httptest.NewRecorder()
		a.handleOwnOperationPause(response, request)
		return response
	}
	pause := func(clientID string, paused bool) string {
		return fmt.Sprintf(`{"operation_id":%q,"client_id":%q,"paused":%v}`, id, clientID, paused)
	}
	for _, tc := range []struct {
		name, method, body string
		who                principal
		want               int
	}{
		{"other account", http.MethodPost, pause("browser-1", true), principal{Username: "other", Role: "developer"}, http.StatusNotFound},
		{"other role", http.MethodPost, pause("browser-1", true), principal{Username: "developer-a", Role: "operator"}, http.StatusNotFound},
		{"other page", http.MethodPost, pause("browser-2", true), p, http.StatusNotFound},
		{"no operation", http.MethodPost, `{"client_id":"browser-1","paused":true}`, p, http.StatusBadRequest},
		{"no page", http.MethodPost, fmt.Sprintf(`{"operation_id":%q,"paused":true}`, id), p, http.StatusBadRequest},
		{"no state", http.MethodPost, fmt.Sprintf(`{"operation_id":%q,"client_id":"browser-1"}`, id), p, http.StatusBadRequest},
		{"GET", http.MethodGet, "", p, http.StatusMethodNotAllowed},
	} {
		if w := send(tc.method, tc.who, tc.body); w.Code != tc.want {
			t.Fatalf("%s: %d %s, want %d", tc.name, w.Code, w.Body.String(), tc.want)
		}
	}
	if operationState(t, tracker, id).Paused {
		t.Fatal("a refused request paused the transfer")
	}
	for _, paused := range []bool{true, true, false, false, true} {
		w := send(http.MethodPost, p, pause("browser-1", paused))
		var body struct{ OK, Paused bool }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || !body.OK || body.Paused != paused || operationState(t, tracker, id).Paused != paused {
			t.Fatalf("paused=%v: %d %s", paused, w.Code, w.Body.String())
		}
	}
	tracker.fileProgress("file-1", 100)
	if w := send(http.MethodPost, p, pause("browser-1", true)); w.Code != http.StatusConflict {
		t.Fatalf("paused after the last byte: %d %s", w.Code, w.Body.String())
	}

	// What is not an upload cannot be reached here, as with ending it.
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/restart", nil)
	r.Header.Set("X-JarPilot-Client-Operation", "browser-1")
	_, id = tracker.begin(r, p, "127.0.0.1")
	if w := send(http.MethodPost, p, pause("browser-1", true)); w.Code != http.StatusNotFound {
		t.Fatalf("a restart was addressed as an upload: %d", w.Code)
	}
}

func TestOperationPauseRouteFollowsTheCancelPermission(t *testing.T) {
	h, accounts := newRolesTestServer(t, map[string]roleDefinition{
		"auditor": {Base: "viewer", Menus: []string{"operations"}},
		"ender":   {Base: "viewer", Menus: []string{"operations"}, Actions: []string{"operations.cancel"}},
	}, map[string]string{"u-auditor": "auditor", "u-ender": "ender", "u-dev": "developer", "u-limited": "ender"})
	if err := accounts.setNodeAccess("u-limited", false, []string{"another"}); err != nil {
		t.Fatal(err)
	}
	tracker := h.(*handlerWithConsoles).consoles.api.getOperations()
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar", nil)
	r.Header.Set("X-JarPilot-Client-Operation", "browser-1")
	r, id := tracker.begin(r, principal{Username: "u-dev", Role: "developer"}, "127.0.0.1")
	tracker.registerFile(r, "file-1")
	tracker.startFileTransfer("file-1", "node-a", 100)
	tracker.setFileCancel("file-1", func() {})
	post := func(path, user, body string) *httptest.ResponseRecorder {
		password := rolesTestPassword
		if user == "admin" {
			password = "initial-admin-password"
		}
		return basicRequest(t, h, http.MethodPost, path, user, password, []byte(body))
	}
	path := "/api/operations/" + id + "/pause"
	for _, tc := range []struct {
		name, path, user, body string
		want                   int
	}{
		{"read-only auditor", path, "u-auditor", `{"paused":true}`, http.StatusForbidden},
		{"developer on the shared list", path, "u-dev", `{"paused":true}`, http.StatusForbidden},
		{"account without this machine", path, "u-limited", `{"paused":true}`, http.StatusNotFound},
		{"unknown operation", "/api/operations/999/pause", "admin", `{"paused":true}`, http.StatusNotFound},
		{"not a number", "/api/operations/mine/x/pause", "admin", `{"paused":true}`, http.StatusNotFound},
		{"no state", path, "admin", `{}`, http.StatusBadRequest},
	} {
		if w := post(tc.path, tc.user, tc.body); w.Code != tc.want {
			t.Fatalf("%s: %d %s, want %d", tc.name, w.Code, w.Body.String(), tc.want)
		}
	}
	if operationState(t, tracker, id).Paused {
		t.Fatal("a refused request paused the transfer")
	}
	if w := post(path, "u-ender", `{"paused":true}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"paused":true`) || !operationState(t, tracker, id).Paused {
		t.Fatalf("pause: %d %s", w.Code, w.Body.String())
	}
	// The uploader continues its own transfer, whoever paused it.
	if w := post("/api/operations/mine/pause", "u-dev", fmt.Sprintf(`{"operation_id":%q,"client_id":"browser-1","paused":false}`, id)); w.Code != http.StatusOK || operationState(t, tracker, id).Paused {
		t.Fatalf("continue by the uploader: %d %s", w.Code, w.Body.String())
	}
	tracker.fileProgress("file-1", 100)
	if w := post(path, "admin", `{"paused":true}`); w.Code != http.StatusConflict {
		t.Fatalf("paused after the last byte: %d %s", w.Code, w.Body.String())
	}
}

// Agents too old for transfers over the control connection fetch the file
// over HTTP: a pause holds the next piece back, and ending cuts it off.
func TestHTTPDownloadWaitsWhilePaused(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	fileID := "0123456789abcdef.bin"
	data := bytes.Repeat([]byte("x"), 200000)
	if err := os.WriteFile(filepath.Join(paths.UploadsDir(), fileID), data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, end := range []bool{false, true} {
		tracker := newOperationTracker()
		r, id := tracker.begin(httptest.NewRequest(http.MethodPost, "/api/nodes/n/jdks", nil), principal{Username: "admin", Role: "admin"}, "127.0.0.1")
		tracker.registerFile(r, fileID)
		requests := make(chan proto.Message, 1)
		hub := NewHub("shared-secret", paths.NodesFile())
		hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", Version: "0.20.0"}, conn: &agentConn{pending: map[string]chan *proto.Message{},
			writeFn: func(m *proto.Message) error { requests <- *m; return nil }}}
		a := &apiServer{paths: paths, hub: hub, cfg: &Config{Token: "shared-secret"}, operations: tracker}
		called := make(chan error, 1)
		go func() {
			_, err := a.callFile("n", proto.ActionJdkInstall, "", proto.JdkInstallPayload{FileID: fileID, Size: int64(len(data))}, time.Minute)
			called <- err
		}()
		sent := <-requests
		if err := tracker.setPaused(id, true); err != nil {
			t.Fatalf("download by an old Agent cannot be paused: %v", err)
		}
		get := httptest.NewRequest(http.MethodGet, "/api/files/"+fileID, nil)
		get.Header.Set("X-JarPilot-Token", "shared-secret")
		w := httptest.NewRecorder()
		done := make(chan bool, 1)
		go func() { a.handleFileDownload(w, get); done <- true }()
		stillWaiting(t, done, "the download")
		if state := operationState(t, tracker, id); state.TransferBytes != 0 || !state.Paused {
			t.Fatalf("bytes went out while paused: %+v", state)
		}
		if end {
			if err := tracker.cancel(id); err != nil {
				t.Fatal(err)
			}
			waitResult(t, done, true, "the download")
			if err := <-called; err != errOperationCancelled || w.Body.Len() != 0 {
				t.Fatalf("ended download: %v, %d bytes", err, w.Body.Len())
			}
			continue
		}
		if err := tracker.setPaused(id, false); err != nil {
			t.Fatal(err)
		}
		waitResult(t, done, true, "the download")
		if !bytes.Equal(w.Body.Bytes(), data) {
			t.Fatalf("continued download: %d of %d bytes", w.Body.Len(), len(data))
		}
		if err := tracker.setPaused(id, true); err == nil {
			t.Fatal("paused after the Agent had the whole file")
		}
		conn := hub.nodes["n"].conn
		conn.pendingMu.Lock()
		conn.pending[sent.ID] <- &proto.Message{Type: proto.TypeResp, ID: sent.ID, OK: true}
		conn.pendingMu.Unlock()
		if err := <-called; err != nil {
			t.Fatal(err)
		}
	}
}

// The pause comes before the send limit: a download that is held back takes
// none of the bandwidth the other transfers share, and keeps to the limit once
// it goes on.
func TestOperationPauseComesBeforeTheSendLimit(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	const rate = 256 << 10
	a := &apiServer{paths: paths, cfg: &Config{Token: "shared-secret"}, operations: newOperationTracker(), transfer: newTransferLimits(paths.Base)}
	if err := a.transfer.save(transferLimitSettings{Send: rate}); err != nil {
		t.Fatal(err)
	}
	fileID := "0123456789abcdef.bin"
	data := bytes.Repeat([]byte("x"), 200000)
	if err := os.WriteFile(filepath.Join(paths.UploadsDir(), fileID), data, 0o600); err != nil {
		t.Fatal(err)
	}
	r, id := a.operations.begin(httptest.NewRequest(http.MethodPost, "/api/nodes/n/jdks", nil), principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	a.operations.registerFile(r, fileID)
	a.operations.startFileTransfer(fileID, "node-a", int64(len(data)))
	if !a.operations.setFileCancel(fileID, func() {}) {
		t.Fatal("transfer not cancellable")
	}
	if err := a.operations.setPaused(id, true); err != nil {
		t.Fatal(err)
	}
	// Every reservation moves the bucket's clock, and its tokens with it.
	bucket := func() (float64, time.Time) {
		limit := a.transfer.sendLimiter()
		limit.mu.Lock()
		defer limit.mu.Unlock()
		return limit.tokens, limit.last
	}
	tokens, last := bucket()
	get := httptest.NewRequest(http.MethodGet, "/api/files/"+fileID, nil)
	get.Header.Set("X-JarPilot-Token", "shared-secret")
	w := httptest.NewRecorder()
	done := make(chan bool, 1)
	go func() { a.handleFileDownload(w, get); done <- true }()
	stillWaiting(t, done, "the download")
	if nowTokens, nowLast := bucket(); nowTokens != tokens || !nowLast.Equal(last) {
		t.Fatalf("the paused download reserved bandwidth: %v tokens, %v before", nowTokens, tokens)
	}
	if state := operationState(t, a.operations, id); state.TransferBytes != 0 || !state.Paused {
		t.Fatalf("bytes went out while paused: %+v", state)
	}

	started := time.Now()
	if err := a.operations.setPaused(id, false); err != nil {
		t.Fatal(err)
	}
	waitResult(t, done, true, "the download")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatalf("continued download: HTTP %d, %d of %d bytes", w.Code, w.Body.Len(), len(data))
	}
	// A quarter second's worth may go at once after the pause.
	if elapsed, least := time.Since(started), time.Duration(float64(len(data)-rate/4)/rate*float64(time.Second)); elapsed < least {
		t.Fatalf("%d bytes after %v at %d bytes/s, want at least %v", len(data), elapsed, rate, least)
	}
}

// A jump Agent is skipped once the Agent behind it has failed. Nothing is sent
// to it, so the batch ends by itself although it is paused; ending the batch
// still counts.
func TestAgentUpgradePauseDoesNotHoldBackASkippedJump(t *testing.T) {
	const skippedForChild, notStarted = "下级 Agent 升级失败或未重新上线，跳过跳板以保留连接", "操作已终止，未开始此节点"
	for _, tc := range []struct {
		name, jumpError string
		end             bool
	}{
		{"paused", skippedForChild, false},
		{"ended while paused", notStarted, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := NewPaths(t.TempDir())
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			hub := NewHub("token", paths.NodesFile())
			sent := make(chan proto.Message, 1)
			inner := &agentConn{dialEndpoint: "via://jump/10.0.0.2:7720", pending: map[string]chan *proto.Message{},
				writeFn: func(m *proto.Message) error { sent <- *m; return nil }}
			jump := &agentConn{pending: map[string]chan *proto.Message{},
				writeFn: func(m *proto.Message) error { t.Errorf("the skipped jump was sent %s", m.Action); return nil }}
			hub.nodes["inner"] = &nodeEntry{info: proto.NodeInfo{ID: "inner", PreserveUpgrade: true, ControlFiles: true}, conn: inner}
			hub.nodes["jump"] = &nodeEntry{info: proto.NodeInfo{ID: "jump", PreserveUpgrade: true, ControlFiles: true}, conn: jump}
			h := NewHandler(hub, &Config{Token: "token", UIPassword: "admin-password"}, paths, nil)
			tracker := h.(*handlerWithConsoles).consoles.api.getOperations()

			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			if err := mw.WriteField("targets", "jump,inner"); err != nil {
				t.Fatal(err)
			}
			file, err := mw.CreateFormFile("file", "agent.bin")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write([]byte("fake binary")); err != nil {
				t.Fatal(err)
			}
			if err := mw.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/api/agents/upgrade", &body)
			r.Header.Set("Content-Type", mw.FormDataContentType())
			r.SetBasicAuth("admin", "admin-password")
			w := httptest.NewRecorder()
			done := make(chan bool, 1)
			go func() { h.ServeHTTP(w, r); done <- true }()

			var request proto.Message
			select {
			case request = <-sent:
			case <-time.After(10 * time.Second):
				t.Fatal("the upgrade of the inner Agent did not start")
			}
			if request.Action != proto.ActionAgentUpdate {
				t.Fatalf("inner Agent was sent %s", request.Action)
			}
			id := tracker.snapshot()[0].ID
			// Whatever goes wrong, the batch does not outlive the test.
			defer tracker.finish(id)
			if err := tracker.setPaused(id, true); err != nil {
				t.Fatal(err)
			}
			if tc.end {
				if err := tracker.cancel(id); err != nil {
					t.Fatal(err)
				}
			} else {
				inner.pendingMu.Lock()
				inner.pending[request.ID] <- &proto.Message{Type: proto.TypeResp, ID: request.ID, Error: "磁盘空间不足"}
				inner.pendingMu.Unlock()
			}
			waitResult(t, done, true, "the paused batch")

			var result struct {
				Cancelled bool `json:"cancelled"`
				Results   []struct {
					Node    string `json:"node"`
					OK      bool   `json:"ok"`
					Skipped bool   `json:"skipped"`
					Error   string `json:"error"`
				} `json:"results"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || len(result.Results) != 2 || result.Cancelled != tc.end {
				t.Fatalf("batch result: %v, %d %s", err, w.Code, w.Body.String())
			}
			if first := result.Results[0]; first.Node != "inner" || first.OK || first.Skipped || first.Error == "" {
				t.Fatalf("inner Agent: %+v", first)
			}
			if second := result.Results[1]; second.Node != "jump" || second.OK || !second.Skipped || second.Error != tc.jumpError {
				t.Fatalf("jump Agent: %+v, want %q", second, tc.jumpError)
			}
		})
	}
}
