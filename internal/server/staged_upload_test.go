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
