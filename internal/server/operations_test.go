package server

import (
	"bytes"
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
