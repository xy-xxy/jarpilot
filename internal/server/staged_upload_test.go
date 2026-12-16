package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/secretbox"

	"jarpilot/internal/proto"
)

func TestStagedUploadChunksBindOwnerAndTarget(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{paths: paths}
	owner := principal{Username: "alice", Role: "admin", RoleID: "admin", Hash: "hash-a"}
	other := principal{Username: "bob", Role: "admin", RoleID: "admin", Hash: "hash-b"}
	base := "/api/nodes/n/services/app/file"
	request := func(stage string, body []byte, p principal, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, base+"?upload_stage="+stage, bytes.NewReader(body))
		for key, value := range headers {
			r.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		a.handleStagedUpload(w, r, p)
		return w
	}
	contents := bytes.Repeat([]byte("a"), stagedChunkSize+9)
	meta, _ := json.Marshal(map[string]any{"size": len(contents), "filename": "config.zip", "fields": map[string]string{"path": "config.zip", "extract": "1"}})
	created := request("init", meta, owner, nil)
	if created.Code != http.StatusCreated {
		t.Fatalf("init: %d %s", created.Code, created.Body.String())
	}
	var info struct {
		UploadID string `json:"upload_id"`
		Chunks   int    `json:"chunks"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &info); err != nil || info.Chunks != 2 {
		t.Fatalf("init response: %+v %v", info, err)
	}
	chunk := func(index int, data []byte, p principal) *httptest.ResponseRecorder {
		return request("chunk", data, p, map[string]string{"X-JarPilot-Upload-ID": info.UploadID, "X-JarPilot-Chunk-Index": strconv.Itoa(index)})
	}
	if got := chunk(0, contents[:stagedChunkSize], other); got.Code != http.StatusNotFound {
		t.Fatalf("other owner wrote chunk: %d", got.Code)
	}
	if got := chunk(1, contents[stagedChunkSize:], owner); got.Code != http.StatusOK {
		t.Fatalf("out-of-order chunk: %d %s", got.Code, got.Body.String())
	}
	if _, _, _, _, err := a.takeStagedUpload(withPrincipal(httptest.NewRequest(http.MethodPost, base, nil), owner), info.UploadID, ".bin"); err == nil {
		t.Fatal("incomplete file accepted")
	}
	if got := chunk(0, contents[:stagedChunkSize], owner); got.Code != http.StatusOK {
		t.Fatalf("first chunk: %d %s", got.Code, got.Body.String())
	}
	if got := chunk(0, contents[:stagedChunkSize], owner); got.Code != http.StatusOK {
		t.Fatalf("identical retry rejected: %d", got.Code)
	}
	if got := chunk(0, bytes.Repeat([]byte("b"), stagedChunkSize), owner); got.Code != http.StatusConflict {
		t.Fatalf("changed retry accepted: %d", got.Code)
	}
	if _, _, _, _, err := a.takeStagedUpload(withPrincipal(httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/other/file", nil), owner), info.UploadID, ".bin"); err == nil {
		t.Fatal("upload reused for another service")
	}
	id, digest, size, fields, err := a.takeStagedUpload(withPrincipal(httptest.NewRequest(http.MethodPost, base, nil), owner), info.UploadID, ".bin")
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(contents)
	if size != int64(len(contents)) || digest != hex.EncodeToString(want[:]) || fields["path"] != "config.zip" {
		t.Fatalf("wrong result: %d %s %+v", size, digest, fields)
	}
	stored, err := os.ReadFile(filepath.Join(paths.UploadsDir(), id))
	if err != nil || !bytes.Equal(stored, contents) {
		t.Fatalf("staged file differs: %v", err)
	}
	_ = os.Remove(filepath.Join(paths.UploadsDir(), id))
}

func TestStagedUploadRejectsInvalidSizeAndCleansCancel(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{paths: paths}
	p := principal{Username: "alice", Role: "admin"}
	base := "/api/nodes/n/services/app/jar"
	init := func(size int64) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"size": size, "filename": "app.jar"})
		r := httptest.NewRequest(http.MethodPost, base+"?upload_stage=init", strings.NewReader(string(body)))
		w := httptest.NewRecorder()
		a.handleStagedUpload(w, r, p)
		return w
	}
	if got := init(maxUploadSize + 1); got.Code != http.StatusBadRequest {
		t.Fatalf("oversize: %d", got.Code)
	}
	created := init(5)
	if created.Code != http.StatusCreated {
		t.Fatalf("init: %d", created.Code)
	}
	var info struct {
		UploadID string `json:"upload_id"`
	}
	_ = json.Unmarshal(created.Body.Bytes(), &info)
	r := httptest.NewRequest(http.MethodPost, base+"?upload_stage=cancel", nil)
	r.Header.Set("X-JarPilot-Upload-ID", info.UploadID)
	w := httptest.NewRecorder()
	a.handleStagedUpload(w, r, p)
	if w.Code != http.StatusOK {
		t.Fatalf("cancel: %d", w.Code)
	}
	if _, err := os.Stat(filepath.Join(paths.UploadsDir(), info.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("cancel kept staged file: %v", err)
	}
}

// A paused upload sends no chunks. Its keepalive keeps what it has sent past
// the 30 idle minutes, for the account and the address that began it only.
func TestStagedUploadKeepaliveRenewsOnlyOwnUpload(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{paths: paths, transfer: newTransferLimits(paths.Base)}
	owner := principal{Username: "alice", Role: "admin", RoleID: "admin", Hash: "hash-a"}
	other := principal{Username: "bob", Role: "admin", RoleID: "admin", Hash: "hash-b"}
	base := "/api/nodes/n/services/app/file"
	request := func(url string, body []byte, p principal, id string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if id != "" {
			r.Header.Set("X-JarPilot-Upload-ID", id)
		}
		w := httptest.NewRecorder()
		a.handleStagedUpload(w, r, p)
		return w
	}
	contents := bytes.Repeat([]byte("k"), stagedChunkSize+5)
	meta, _ := json.Marshal(map[string]any{"size": len(contents), "filename": "app.conf", "fields": map[string]string{"path": "app.conf"}})
	created := request(base+"?upload_stage=init", meta, owner, "")
	var info struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &info); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("init: %d %s", created.Code, created.Body.String())
	}
	chunk := func(index int, data []byte) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, base+"?upload_stage=chunk", bytes.NewReader(data))
		r.Header.Set("X-JarPilot-Upload-ID", info.UploadID)
		r.Header.Set("X-JarPilot-Chunk-Index", strconv.Itoa(index))
		w := httptest.NewRecorder()
		a.handleStagedUpload(w, r, owner)
		return w
	}
	if got := chunk(0, contents[:stagedChunkSize]); got.Code != http.StatusOK {
		t.Fatalf("first chunk: %d %s", got.Code, got.Body.String())
	}
	// idle sets the upload to how it stands after its idle time has run out,
	// just before the timer drops it.
	idle := func() time.Time {
		t.Helper()
		a.uploadMu.Lock()
		defer a.uploadMu.Unlock()
		stage := a.uploads[info.UploadID]
		if stage == nil {
			t.Fatal("staged upload is gone")
		}
		stage.expires = time.Now().Add(-time.Second)
		return stage.expires
	}
	expires := func() (time.Time, bool) {
		a.uploadMu.Lock()
		defer a.uploadMu.Unlock()
		stage := a.uploads[info.UploadID]
		if stage == nil {
			return time.Time{}, false
		}
		return stage.expires, true
	}

	// Nobody else, no other address and no other ID renews it.
	stale := idle()
	for name, refused := range map[string]*httptest.ResponseRecorder{
		"another account": request(base+"?upload_stage=keepalive", nil, other, info.UploadID),
		"another service": request("/api/nodes/n/services/other/file?upload_stage=keepalive", nil, owner, info.UploadID),
		"another machine": request("/api/nodes/m/services/app/file?upload_stage=keepalive", nil, owner, info.UploadID),
		"another query":   request(base+"?upload_stage=keepalive&restart=1", nil, owner, info.UploadID),
		"unknown ID":      request(base+"?upload_stage=keepalive", nil, owner, "0123456789abcdef.bin"),
		"no ID":           request(base+"?upload_stage=keepalive", nil, owner, ""),
	} {
		if refused.Code != http.StatusNotFound || !strings.Contains(refused.Body.String(), "分片上传不存在或已过期") {
			t.Errorf("%s: keepalive answered %d %s", name, refused.Code, refused.Body.String())
		}
	}
	if got, ok := expires(); !ok || !got.Equal(stale) {
		t.Fatalf("a refused keepalive changed the upload: %v %v", got, ok)
	}

	// The owner's keepalive does, and tells the upload limit as it is now.
	if err := a.transfer.save(transferLimitSettings{Upload: 3 << 20}); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	kept := request(base+"?upload_stage=keepalive", nil, owner, info.UploadID)
	var reply struct {
		OK        bool  `json:"ok"`
		RateLimit int64 `json:"rate_limit"`
	}
	if err := json.Unmarshal(kept.Body.Bytes(), &reply); err != nil || kept.Code != http.StatusOK || !reply.OK || reply.RateLimit != 3<<20 {
		t.Fatalf("keepalive: %d %s", kept.Code, kept.Body.String())
	}
	if got, ok := expires(); !ok || got.Before(before.Add(stagedIdleTime)) || got.After(time.Now().Add(stagedIdleTime)) {
		t.Fatalf("keepalive set expiry %v, want %v from now", got, stagedIdleTime)
	}
	// The timer of the old deadline finds the upload renewed and leaves it.
	a.expireStagedUpload(info.UploadID)
	if got := chunk(1, contents[stagedChunkSize:]); got.Code != http.StatusOK {
		t.Fatalf("chunk after keepalive: %d %s", got.Code, got.Body.String())
	}

	// Without a keepalive the same timer drops it, and none revives it.
	idle()
	a.expireStagedUpload(info.UploadID)
	if _, err := os.Stat(filepath.Join(paths.UploadsDir(), info.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("expired upload kept its file: %v", err)
	}
	if got := request(base+"?upload_stage=keepalive", nil, owner, info.UploadID); got.Code != http.StatusNotFound {
		t.Fatalf("keepalive of an expired upload: %d %s", got.Code, got.Body.String())
	}

	// Nor one that was cancelled.
	created = request(base+"?upload_stage=init", meta, owner, "")
	if err := json.Unmarshal(created.Body.Bytes(), &info); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("second init: %d %s", created.Code, created.Body.String())
	}
	if got := request(base+"?upload_stage=keepalive", nil, owner, info.UploadID); got.Code != http.StatusOK {
		t.Fatalf("keepalive of the second upload: %d %s", got.Code, got.Body.String())
	}
	if got := request(base+"?upload_stage=cancel", nil, owner, info.UploadID); got.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", got.Code, got.Body.String())
	}
	if got := request(base+"?upload_stage=keepalive", nil, owner, info.UploadID); got.Code != http.StatusNotFound || !strings.Contains(got.Body.String(), "分片上传不存在或已过期") {
		t.Fatalf("keepalive of a cancelled upload: %d %s", got.Code, got.Body.String())
	}
	// A path that takes no uploads has no keepalive either.
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/start?upload_stage=keepalive", nil)
	w := httptest.NewRecorder()
	a.handleStagedUpload(w, r, owner)
	if w.Code != http.StatusNotFound {
		t.Fatalf("keepalive on a path without uploads: %d %s", w.Code, w.Body.String())
	}
}

func TestStagedUploadCompletesOriginalFileRoute(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "token", UIPassword: "admin-password-123"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var forwarded proto.PutFilePayload
	conn.writeFn = func(msg *proto.Message) error {
		if msg.Action != proto.ActionPutFile {
			t.Fatalf("unexpected action %s", msg.Action)
		}
		if err := json.Unmarshal(msg.Payload, &forwarded); err != nil {
			t.Fatal(err)
		}
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		delete(conn.pending, msg.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", ControlFiles: true}, conn: conn}
	handler := NewHandler(hub, cfg, paths, nil)
	base := "/api/nodes/n/services/app/file"
	request := func(url string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://console.example"+url, bytes.NewReader(body))
		r.SetBasicAuth("admin", cfg.UIPassword)
		for key, value := range headers {
			r.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	contents := bytes.Repeat([]byte("z"), stagedChunkSize+3)
	meta, _ := json.Marshal(map[string]any{"size": len(contents), "filename": "app.conf", "fields": map[string]string{"path": "app.conf"}})
	created := request(base+"?upload_stage=init", meta, map[string]string{"Content-Type": "application/json"})
	if created.Code != http.StatusCreated {
		t.Fatalf("init: %d %s", created.Code, created.Body.String())
	}
	var init struct {
		UploadID string `json:"upload_id"`
	}
	_ = json.Unmarshal(created.Body.Bytes(), &init)
	for index, part := range [][]byte{contents[:stagedChunkSize], contents[stagedChunkSize:]} {
		w := request(base+"?upload_stage=chunk", part, map[string]string{"X-JarPilot-Upload-ID": init.UploadID, "X-JarPilot-Chunk-Index": strconv.Itoa(index)})
		if w.Code != http.StatusOK {
			t.Fatalf("chunk %d: %d %s", index, w.Code, w.Body.String())
		}
	}
	finished := request(base, nil, map[string]string{"X-JarPilot-Staged-Upload": init.UploadID})
	if finished.Code != http.StatusOK || forwarded.Size != int64(len(contents)) || forwarded.Path != "app.conf" || forwarded.TransferID == "" {
		t.Fatalf("finish: %d %s %+v", finished.Code, finished.Body.String(), forwarded)
	}
	if entries, err := os.ReadDir(paths.UploadsDir()); err != nil || len(entries) != 0 {
		t.Fatalf("staged files remained: %v %v", entries, err)
	}
}

// A full chunk, encrypted by the page (frames of appCryptoChunkSize, each with
// a 4-byte length and the secretbox overhead, then an empty closing frame),
// stays under 1 MiB: the default request limit of nginx
// (client_max_body_size 1m) and many port forwarders. 2 MiB chunks were
// refused there with 413, so uploads through them failed.
func TestStagedChunksFitCommonForwarderLimits(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{paths: paths}
	body, _ := json.Marshal(map[string]any{"size": 10 << 20, "filename": "a.jar"})
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/jar?upload_stage=init", bytes.NewReader(body))
	w := httptest.NewRecorder()
	a.handleStagedUpload(w, r, principal{Username: "alice", Role: "admin", RoleID: "admin"})
	var created struct {
		ID        string `json:"upload_id"`
		ChunkSize int    `json:"chunk_size"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("init: %d %s", w.Code, w.Body.String())
	}
	defer a.expireStagedUpload(created.ID)
	frames := (created.ChunkSize + appCryptoChunkSize - 1) / appCryptoChunkSize
	encrypted := created.ChunkSize + (frames+1)*(4+secretbox.Overhead)
	if encrypted >= 1<<20 {
		t.Fatalf("a %d-byte chunk is sent as %d bytes, not under the 1 MiB forwarders allow", created.ChunkSize, encrypted)
	}
}
