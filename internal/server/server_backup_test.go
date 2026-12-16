package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const restoreTestOrigin = "http://console.example"

// restoreTestServer signs in once: every Basic Auth request would check the
// password again, which is slow under the race detector.
type restoreTestServer struct {
	t      *testing.T
	h      http.Handler
	a      *apiServer
	paths  Paths
	cookie *http.Cookie
	csrf   string
}

func newRestoreTestServer(t *testing.T) *restoreTestServer {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "token", UIPassword: "admin-password-123"}
	h := NewHandler(NewHub(cfg.Token, paths.NodesFile()), cfg, paths, nil)
	s := &restoreTestServer{t: t, h: h, a: h.(*handlerWithConsoles).consoles.api, paths: paths}
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": cfg.UIPassword})
	r := httptest.NewRequest(http.MethodPost, restoreTestOrigin+"/api/login", bytes.NewReader(body))
	r.Header.Set("Origin", restoreTestOrigin)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	s.cookie = w.Result().Cookies()[0]
	r = httptest.NewRequest(http.MethodGet, restoreTestOrigin+"/api/me", nil)
	r.AddCookie(s.cookie)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var me map[string]string
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &me) != nil || me["csrf"] == "" {
		t.Fatalf("identity: %d %s", w.Code, w.Body.String())
	}
	s.csrf = me["csrf"]
	return s
}

func (s *restoreTestServer) request(method, url string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(method, restoreTestOrigin+url, bytes.NewReader(body))
	r.AddCookie(s.cookie)
	if method != http.MethodGet {
		r.Header.Set("Origin", restoreTestOrigin)
		r.Header.Set("X-JarPilot-CSRF", s.csrf)
	}
	for key, value := range headers {
		r.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w
}

// stage uploads data in chunks as the page does and returns the upload ID.
func (s *restoreTestServer) stage(data []byte) string {
	s.t.Helper()
	meta, _ := json.Marshal(map[string]any{"size": len(data), "filename": "backup.zip", "fields": map[string]string{}})
	created := s.request(http.MethodPost, "/api/server/restore?upload_stage=init", meta, map[string]string{"Content-Type": "application/json"})
	var info struct {
		UploadID  string `json:"upload_id"`
		ChunkSize int    `json:"chunk_size"`
		Chunks    int    `json:"chunks"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &info); err != nil || created.Code != http.StatusCreated || !strings.HasSuffix(info.UploadID, ".bin") {
		s.t.Fatalf("init: %d %s", created.Code, created.Body.String())
	}
	for index := 0; index < info.Chunks; index++ {
		end := (index + 1) * info.ChunkSize
		if end > len(data) {
			end = len(data)
		}
		got := s.request(http.MethodPost, "/api/server/restore?upload_stage=chunk", data[index*info.ChunkSize:end],
			map[string]string{"X-JarPilot-Upload-ID": info.UploadID, "X-JarPilot-Chunk-Index": strconv.Itoa(index)})
		if got.Code != http.StatusOK {
			s.t.Fatalf("chunk %d: %d %s", index, got.Code, got.Body.String())
		}
	}
	return info.UploadID
}

func (s *restoreTestServer) pending() []byte {
	data, err := os.ReadFile(filepath.Join(s.paths.Base, pendingRestoreName))
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	return data
}

func (s *restoreTestServer) stagedFiles() int {
	s.t.Helper()
	entries, err := os.ReadDir(s.paths.UploadsDir())
	if err != nil {
		s.t.Fatal(err)
	}
	return len(entries)
}

// restoreTestBackup is a valid backup with filler that keeps its size:
// events.json holds bytes that do not compress.
func restoreTestBackup(t *testing.T, filler int) []byte {
	t.Helper()
	source := t.TempDir()
	files := map[string]string{"server.yaml": "token: tok123\nlisten_addr: 127.0.0.1:7700\n", "users.json": `{"users":[]}`, "nodes.json": `[]`}
	if filler > 0 {
		// A JSON string of pseudo-random letters.
		noise := make([]byte, filler)
		state := uint32(2463534242)
		for i := range noise {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			noise[i] = 'a' + byte(state%26)
		}
		files["events.json"] = `{"noise":"` + string(noise) + `"}`
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if _, err := WriteServerBackup(source, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func restoreTestForm(t *testing.T, data []byte) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "backup.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), form.FormDataContentType()
}

// The page uploads the backup in chunks, so that the upload can be paused and
// continued; the restore then takes the assembled file.
func TestServerBackupRestoreFromStagedUpload(t *testing.T) {
	s := newRestoreTestServer(t)
	// Larger than one chunk even when compressed, so that the file is put
	// together from several.
	backup := restoreTestBackup(t, 3*stagedChunkSize)
	if len(backup) <= stagedChunkSize || len(backup) > maxRequestBodySize {
		t.Fatalf("test backup is %d bytes, want more than one chunk and at most 4 MiB", len(backup))
	}
	id := s.stage(backup)
	// A paused upload keeps its slices through the keepalive of this route too.
	if got := s.request(http.MethodPost, "/api/server/restore?upload_stage=keepalive", nil, map[string]string{"X-JarPilot-Upload-ID": id}); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"ok":true`) {
		t.Fatalf("keepalive: %d %s", got.Code, got.Body.String())
	}
	if got := s.request(http.MethodGet, "/api/server/restore", nil, nil); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"pending":false`) {
		t.Fatalf("pending before restore: %d %s", got.Code, got.Body.String())
	}
	restored := s.request(http.MethodPost, "/api/server/restore", nil, map[string]string{"X-JarPilot-Staged-Upload": id})
	var reply struct {
		Staged  []string `json:"staged"`
		Restart bool     `json:"restart_required"`
	}
	if err := json.Unmarshal(restored.Body.Bytes(), &reply); err != nil || restored.Code != http.StatusOK || !reply.Restart {
		t.Fatalf("restore: %d %s", restored.Code, restored.Body.String())
	}
	if strings.Join(reply.Staged, ",") != "server.yaml,users.json,nodes.json,events.json" {
		t.Fatalf("staged files: %v", reply.Staged)
	}
	if !bytes.Equal(s.pending(), backup) {
		t.Fatal("the staged restore is not the uploaded backup")
	}
	if left := s.stagedFiles(); left != 0 {
		t.Fatalf("%d upload files left after the restore", left)
	}
	if got := s.request(http.MethodGet, "/api/server/restore", nil, nil); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"pending":true`) {
		t.Fatalf("pending after restore: %d %s", got.Code, got.Body.String())
	}
	// The upload is used once.
	if again := s.request(http.MethodPost, "/api/server/restore", nil, map[string]string{"X-JarPilot-Staged-Upload": id}); again.Code != http.StatusBadRequest {
		t.Fatalf("staged upload used twice: %d %s", again.Code, again.Body.String())
	}
	// Cancelling the restore is no upload: it still works, and takes no chunks.
	if got := s.request(http.MethodDelete, "/api/server/restore", nil, nil); got.Code != http.StatusOK || s.pending() != nil {
		t.Fatalf("cancel restore: %d %s", got.Code, got.Body.String())
	}
	if got := s.request(http.MethodDelete, "/api/server/restore?upload_stage=init", []byte(`{"size":1,"filename":"a"}`), nil); got.Code != http.StatusNotFound {
		t.Fatalf("DELETE took a chunked upload: %d %s", got.Code, got.Body.String())
	}

	// What is uploaded is checked as before: a file that is no backup stages
	// nothing and leaves no upload file behind.
	id = s.stage(bytes.Repeat([]byte("not a zip "), 100))
	if refused := s.request(http.MethodPost, "/api/server/restore", nil, map[string]string{"X-JarPilot-Staged-Upload": id}); refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), "不是有效的备份 ZIP") {
		t.Fatalf("invalid backup: %d %s", refused.Code, refused.Body.String())
	}
	if s.pending() != nil || s.stagedFiles() != 0 {
		t.Fatalf("an invalid backup was staged, or its upload kept: %d upload files", s.stagedFiles())
	}
	// A file not yet complete is not restored either.
	meta, _ := json.Marshal(map[string]any{"size": len(backup), "filename": "backup.zip"})
	created := s.request(http.MethodPost, "/api/server/restore?upload_stage=init", meta, map[string]string{"Content-Type": "application/json"})
	var info struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &info); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("init: %d %s", created.Code, created.Body.String())
	}
	if partial := s.request(http.MethodPost, "/api/server/restore", nil, map[string]string{"X-JarPilot-Staged-Upload": info.UploadID}); partial.Code != http.StatusBadRequest || !strings.Contains(partial.Body.String(), "未上传的分片") || s.pending() != nil {
		t.Fatalf("incomplete upload: %d %s", partial.Code, partial.Body.String())
	}
	if got := s.request(http.MethodPost, "/api/server/restore?upload_stage=cancel", nil, map[string]string{"X-JarPilot-Upload-ID": info.UploadID}); got.Code != http.StatusOK || s.stagedFiles() != 0 {
		t.Fatalf("cancel upload: %d %s", got.Code, got.Body.String())
	}
}

// A backup over 4 MiB is refused when its upload begins, before any chunk is
// sent; one of exactly 4 MiB may begin.
func TestServerBackupRestoreRefusesOversizeBeforeChunks(t *testing.T) {
	s := newRestoreTestServer(t)
	init := func(size int) *httptest.ResponseRecorder {
		meta, _ := json.Marshal(map[string]any{"size": size, "filename": "backup.zip"})
		return s.request(http.MethodPost, "/api/server/restore?upload_stage=init", meta, map[string]string{"Content-Type": "application/json"})
	}
	refused := init(maxRequestBodySize + 1)
	if refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), "备份文件无效或超过 4 MiB") {
		t.Fatalf("oversize init: %d %s", refused.Code, refused.Body.String())
	}
	if left := s.stagedFiles(); left != 0 {
		t.Fatalf("refused upload left %d files", left)
	}
	s.a.uploadMu.Lock()
	open := len(s.a.uploads)
	s.a.uploadMu.Unlock()
	if open != 0 {
		t.Fatalf("refused upload left %d open uploads", open)
	}
	allowed := init(maxRequestBodySize)
	var info struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal(allowed.Body.Bytes(), &info); err != nil || allowed.Code != http.StatusCreated {
		t.Fatalf("4 MiB init: %d %s", allowed.Code, allowed.Body.String())
	}
	if got := s.request(http.MethodPost, "/api/server/restore?upload_stage=cancel", nil, map[string]string{"X-JarPilot-Upload-ID": info.UploadID}); got.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", got.Code, got.Body.String())
	}
	// Other uploads keep their 2 GiB.
	other, _ := json.Marshal(map[string]any{"size": maxRequestBodySize + 1, "filename": "jarpilot-server"})
	larger := s.request(http.MethodPost, "/api/server/upgrade?upload_stage=init", other, map[string]string{"Content-Type": "application/json"})
	if err := json.Unmarshal(larger.Body.Bytes(), &info); err != nil || larger.Code != http.StatusCreated {
		t.Fatalf("another upload over 4 MiB: %d %s", larger.Code, larger.Body.String())
	}
	if got := s.request(http.MethodPost, "/api/server/upgrade?upload_stage=cancel", nil, map[string]string{"X-JarPilot-Upload-ID": info.UploadID}); got.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", got.Code, got.Body.String())
	}
	// The address is an upload for POST alone, and for nobody below the super
	// administrator; no MCP token restores a backup, in chunks or otherwise.
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPut} {
		if uploadRequest(httptest.NewRequest(method, "/api/server/restore", nil)) {
			t.Errorf("%s /api/server/restore counts as an upload", method)
		}
	}
	if !uploadRequest(httptest.NewRequest(http.MethodPost, "/api/server/restore", nil)) || uploadRequest(httptest.NewRequest(http.MethodPost, "/api/server/restore/x", nil)) || uploadRequest(httptest.NewRequest(http.MethodPost, "/api/server/backup", nil)) {
		t.Error("only POST /api/server/restore itself should count as an upload")
	}
	for _, role := range []string{"manager", "operator", "developer", "viewer"} {
		if roleMayMutate(role, http.MethodPost, "/api/server/restore") {
			t.Errorf("%s may upload a backup to restore", role)
		}
	}
	if mcpForbidden(http.MethodPost, "/api/server/restore", false) == "" {
		t.Error("an MCP token may upload a backup to restore")
	}
}

// A multipart "file" still restores, as before the page uploaded in chunks.
func TestServerBackupRestoreStillTakesMultipart(t *testing.T) {
	s := newRestoreTestServer(t)
	backup := restoreTestBackup(t, 0)
	body, contentType := restoreTestForm(t, backup)
	restored := s.request(http.MethodPost, "/api/server/restore", body, map[string]string{"Content-Type": contentType})
	if restored.Code != http.StatusOK || !strings.Contains(restored.Body.String(), `"restart_required":true`) || !bytes.Equal(s.pending(), backup) {
		t.Fatalf("multipart restore: %d %s", restored.Code, restored.Body.String())
	}
	if got := s.request(http.MethodDelete, "/api/server/restore", nil, nil); got.Code != http.StatusOK {
		t.Fatalf("cancel restore: %d %s", got.Code, got.Body.String())
	}
	// Up to 4 MiB of file is read, whatever the form around it adds.
	body, contentType = restoreTestForm(t, bytes.Repeat([]byte("x"), maxRequestBodySize))
	if full := s.request(http.MethodPost, "/api/server/restore", body, map[string]string{"Content-Type": contentType}); full.Code != http.StatusBadRequest || !strings.Contains(full.Body.String(), "不是有效的备份 ZIP") {
		t.Fatalf("4 MiB multipart file: %d %s", full.Code, full.Body.String())
	}
	for _, size := range []int{maxRequestBodySize + 1, maxRequestBodySize + 1<<20} {
		body, contentType = restoreTestForm(t, bytes.Repeat([]byte("x"), size))
		large := s.request(http.MethodPost, "/api/server/restore", body, map[string]string{"Content-Type": contentType})
		if large.Code != http.StatusBadRequest || !strings.Contains(large.Body.String(), "备份文件无效或超过 4 MiB") {
			t.Fatalf("%d-byte multipart file: %d %s", size, large.Code, large.Body.String())
		}
	}
	if empty := s.request(http.MethodPost, "/api/server/restore", nil, nil); empty.Code != http.StatusBadRequest || !strings.Contains(empty.Body.String(), "请选择备份文件") {
		t.Fatalf("restore without a file: %d %s", empty.Code, empty.Body.String())
	}
	if s.pending() != nil || s.stagedFiles() != 0 {
		t.Fatal("a refused restore was staged or left files")
	}
}
