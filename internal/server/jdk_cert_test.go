package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"jarpilot/internal/proto"
)

func TestJdkCertUploadChecksRoleAndForwardsCRT(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}, localHost: "127.0.0.1"}
	var seen []proto.JdkCertImportPayload
	conn.writeFn = func(m *proto.Message) error {
		if m.Action != proto.ActionJdkCertImport {
			t.Fatalf("action %s", m.Action)
		}
		var p proto.JdkCertImportPayload
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			t.Fatal(err)
		}
		seen = append(seen, p)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", JdkCertImport: true, ControlFiles: true}, conn: conn}
	cfg := &Config{ListenAddr: "127.0.0.1:7700", Token: "token", UIPassword: "admin-pass", ViewerPassword: "view-pass"}
	h := NewHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil))
	request := func(pass string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("alias", "company-ca")
		_ = form.WriteField("store_password", "private-password")
		file, _ := form.CreateFormFile("file", "certificate.bin")
		_, _ = file.Write([]byte("certificate bytes"))
		_ = form.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/jdks/jdk17/certs", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.SetBasicAuth("user", pass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := request("view-pass"); got.Code != http.StatusForbidden {
		t.Fatalf("viewer %d: %s", got.Code, got.Body.String())
	}
	if got := request("admin-pass"); got.Code != http.StatusOK {
		t.Fatalf("admin %d: %s", got.Code, got.Body.String())
	}
	if len(seen) != 1 || seen[0].Name != "jdk17" || seen[0].Alias != "company-ca" || seen[0].StorePassword != "private-password" || seen[0].TransferID == "" || !strings.HasSuffix(seen[0].FileID, ".bin") {
		t.Fatalf("Agent payloads: %+v", seen)
	}
	if roleMayMutate("operator", http.MethodPost, "/api/nodes/n/jdks/jdk17/certs") {
		t.Fatal("operator could import JDK certificate")
	}
	hub.nodes["n"].info.JdkCertImport = false
	if got := request("admin-pass"); got.Code != http.StatusConflict {
		t.Fatalf("old Agent %d: %s", got.Code, got.Body.String())
	}
}

func TestJdkCertStagedUploadForwardsCRTAndRedactsAudit(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{ListenAddr: "127.0.0.1:7700", Token: "token", UIPassword: "admin-password-123"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("viewer1", "viewer", "viewer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("viewer1", true, nil); err != nil {
		t.Fatal(err)
	}

	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}, localHost: "127.0.0.1"}
	var seen []proto.JdkCertImportPayload
	var uploadedBytes []byte
	conn.writeFn = func(m *proto.Message) error {
		if m.Action != proto.ActionJdkCertImport {
			t.Fatalf("unexpected action %s", m.Action)
		}
		var p proto.JdkCertImportPayload
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(paths.UploadsDir(), p.FileID))
		if err != nil {
			t.Fatalf("read staged cert file: %v", err)
		}
		uploadedBytes = data
		seen = append(seen, p)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok","backup":"/opt/jdk17/lib/security/cacerts.bak"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", JdkCertImport: true, ControlFiles: true}, conn: conn}
	h := newHandler(hub, cfg, paths, nil, accounts)

	do := func(user, pass, method, url string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://console.example"+url, bytes.NewReader(body))
		r.SetBasicAuth(user, pass)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	const storeSecret = "MyS3cretStorePass!2026"
	crtBytes := []byte("-----BEGIN CERTIFICATE-----\n" + strings.Repeat("MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A\n", 38) + "-----END CERTIFICATE-----\n")
	sum := sha256.Sum256(crtBytes)
	wantSHA := hex.EncodeToString(sum[:])

	initBody, _ := json.Marshal(map[string]any{
		"size":     len(crtBytes),
		"filename": "deepseek.crt",
		"fields": map[string]string{
			"alias":          "deepseek-ca",
			"store_password": storeSecret,
		},
	})

	// Empty JDK segment must be rejected: ServeMux refuses // with 301, and
	// handleStagedUpload directly rejects an uncleaned path with 404.
	if w := do("admin", cfg.UIPassword, http.MethodPost, "/api/nodes/n/jdks//certs?upload_stage=init", initBody, map[string]string{"Content-Type": "application/json"}); w.Code == http.StatusCreated || w.Code == http.StatusOK {
		t.Fatalf("empty JDK name init unexpectedly succeeded: %d %s", w.Code, w.Body.String())
	}
	rawEmpty := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/jdks/jdk17/certs?upload_stage=init", bytes.NewReader(initBody))
	rawEmpty.URL.Path = "/api/nodes/n/jdks//certs"
	rawEmptyRec := httptest.NewRecorder()
	h.(*handlerWithConsoles).consoles.api.handleStagedUpload(rawEmptyRec, rawEmpty, principal{Username: "admin", Role: "admin"})
	if rawEmptyRec.Code != http.StatusNotFound {
		t.Fatalf("raw empty JDK segment init = %d %s, want 404", rawEmptyRec.Code, rawEmptyRec.Body.String())
	}

	// Viewer refused on upload_stage=init: recorded in audit with store_password redacted.
	if w := do("viewer1", "viewer-password-123", http.MethodPost, "/api/nodes/n/jdks/jdk17/certs?upload_stage=init", initBody, map[string]string{"Content-Type": "application/json"}); w.Code != http.StatusForbidden {
		t.Fatalf("viewer init = %d %s, want 403", w.Code, w.Body.String())
	}

	// Admin full staged upload: init -> chunk -> final POST.
	const target = "/api/nodes/n/jdks/jdk17/certs"
	initResp := do("admin", cfg.UIPassword, http.MethodPost, target+"?upload_stage=init", initBody, map[string]string{"Content-Type": "application/json"})
	if initResp.Code != http.StatusCreated {
		t.Fatalf("admin init = %d %s, want 201", initResp.Code, initResp.Body.String())
	}
	var created struct {
		UploadID string `json:"upload_id"`
		Chunks   int    `json:"chunks"`
	}
	if err := json.Unmarshal(initResp.Body.Bytes(), &created); err != nil || created.UploadID == "" || created.Chunks != 1 {
		t.Fatalf("init payload: %+v (%v)", created, err)
	}

	chunkResp := do("admin", cfg.UIPassword, http.MethodPost, target+"?upload_stage=chunk", crtBytes, map[string]string{
		"Content-Type":           "application/octet-stream",
		"X-JarPilot-Upload-ID":   created.UploadID,
		"X-JarPilot-Chunk-Index": "0",
	})
	if chunkResp.Code != http.StatusOK {
		t.Fatalf("chunk = %d %s, want 200", chunkResp.Code, chunkResp.Body.String())
	}

	finalResp := do("admin", cfg.UIPassword, http.MethodPost, target, nil, map[string]string{
		"X-JarPilot-Staged-Upload": created.UploadID,
	})
	if finalResp.Code != http.StatusOK {
		t.Fatalf("final POST = %d %s, want 200", finalResp.Code, finalResp.Body.String())
	}
	if len(seen) != 1 || seen[0].Name != "jdk17" || seen[0].Alias != "deepseek-ca" || seen[0].StorePassword != storeSecret ||
		seen[0].Size != int64(len(crtBytes)) || seen[0].SHA256 != wantSHA || seen[0].TransferID == "" || !strings.HasSuffix(seen[0].FileID, ".bin") {
		t.Fatalf("Agent payload = %+v", seen)
	}
	if !bytes.Equal(uploadedBytes, crtBytes) {
		t.Fatal("uploaded CRT content differed")
	}
	if entries, err := os.ReadDir(paths.UploadsDir()); err != nil || len(entries) != 0 {
		t.Fatalf("staged files not cleaned up: %v %v", entries, err)
	}

	// Verify audit entries never contain plaintext store_password (neither via API nor on disk).
	auditResp := do("admin", cfg.UIPassword, http.MethodGet, "/api/audit?n=50", nil, nil)
	if auditResp.Code != http.StatusOK {
		t.Fatalf("audit GET = %d %s", auditResp.Code, auditResp.Body.String())
	}
	if strings.Contains(auditResp.Body.String(), storeSecret) {
		t.Fatalf("audit API leaked store_password: %s", auditResp.Body.String())
	}
	var auditOut struct {
		Entries []AuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(auditResp.Body.Bytes(), &auditOut); err != nil {
		t.Fatal(err)
	}
	var sawSuccess, sawRedactedRefusal bool
	for _, e := range auditOut.Entries {
		if e.Path == target && e.Status == http.StatusOK && e.Username == "admin" {
			sawSuccess = true
		}
		if e.Path == target && e.Status == http.StatusForbidden && e.Username == "viewer1" && strings.Contains(string(e.Request), `"store_password":"（已隐藏）"`) {
			sawRedactedRefusal = true
		}
	}
	if !sawSuccess || !sawRedactedRefusal {
		t.Fatalf("unexpected audit entries (sawSuccess=%v, sawRedactedRefusal=%v): %s", sawSuccess, sawRedactedRefusal, auditResp.Body.String())
	}
	auditFiles, _ := filepath.Glob(filepath.Join(paths.Base, "audit", "*.log"))
	if len(auditFiles) == 0 {
		t.Fatal("expected daily audit log file on disk")
	}
	for _, file := range auditFiles {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), storeSecret) {
			t.Fatalf("audit file %s leaked store_password: %s", file, raw)
		}
	}
}

func TestJdkCertStagedUploadFallsBackToMultipartForLegacyChild(t *testing.T) {
	childAPI, _, childPaths := newTestController(t, "child-admin-password")
	var mu sync.Mutex
	var seen []proto.JdkCertImportPayload
	var childReceivedBytes []byte
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionJdkCertImport {
			var p proto.JdkCertImportPayload
			if err := json.Unmarshal(m.Payload, &p); err != nil {
				t.Errorf("unmarshal JdkCertImportPayload: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(childPaths.UploadsDir(), p.FileID))
			if err != nil {
				t.Errorf("read child upload file: %v", err)
			}
			mu.Lock()
			seen = append(seen, p)
			childReceivedBytes = data
			mu.Unlock()
		}
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: true, Data: json.RawMessage(`{"result":"ok","backup":"/opt/jdk17/lib/security/cacerts.bak"}`)}
			}
		}()
		return nil
	}
	t.Cleanup(childAPI.hub.registerConn(proto.NodeInfo{
		ID: "n1", Name: "app-01", OS: "linux", Arch: "amd64", JdkCertImport: true, ControlFiles: true,
	}, conn, "10.0.0.5"))

	// Simulate a <= 0.67.4 child controller where /jdks/{name}/certs had upload=false
	// and answered 404 {"error":"该路径不支持分片上传"} on ?upload_stage=init.
	var legacyChild atomic.Bool
	legacyChild.Store(true)
	var rejectedStagedInits atomic.Int32
	var multipartPosts atomic.Int32
	childSrv := httptest.NewServer(securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		childAPI.serveAppCrypto(w, r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if legacyChild.Load() && r.URL.Query().Get("upload_stage") != "" && strings.HasSuffix(r.URL.Path, "/certs") {
				rejectedStagedInits.Add(1)
				writeErr(w, http.StatusNotFound, fmt.Errorf("该路径不支持分片上传"))
				return
			}
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/certs") && r.URL.Query().Get("upload_stage") == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				multipartPosts.Add(1)
			}
			childAPI.mux.ServeHTTP(w, r)
		}))
	})))
	t.Cleanup(childSrv.Close)

	parentAPI, parentHandler, parentPaths := newTestController(t, "parent-admin-password")
	stop := make(chan struct{})
	defer close(stop)
	parentAPI.children.start(stop)

	add, _ := json.Marshal(map[string]string{"name": "旧下级", "url": childSrv.URL, "username": "admin", "password": "child-admin-password"})
	w := basicRequest(t, parentHandler, http.MethodPost, "/api/children", "admin", "parent-admin-password", add)
	if w.Code != http.StatusOK {
		t.Fatalf("add child: %d %s", w.Code, w.Body.String())
	}
	var view childServerView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	waitChildNodes(t, parentHandler, "admin", "parent-admin-password", 1)

	fullID := view.ID + childNodeSeparator + "n1"
	target := "/api/nodes/" + fullID + "/jdks/jdk17/certs"
	crtBytes := []byte("-----BEGIN CERTIFICATE-----\n" + strings.Repeat("MIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBa\n", 26) + "-----END CERTIFICATE-----\n")
	sum := sha256.Sum256(crtBytes)
	wantSHA := hex.EncodeToString(sum[:])

	// Parent viewer and operator accounts must be refused (403) on both
	// ?upload_stage=init and direct multipart POST to a child node's JDK certs.
	for _, acc := range []struct{ user, role, pass string }{
		{"viewer1", "viewer", "viewer-password-123"},
		{"ops1", "operator", "operator-password-123"},
	} {
		if err := parentAPI.accounts.create(acc.user, acc.role, acc.pass); err != nil {
			t.Fatal(err)
		}
		if err := parentAPI.accounts.setNodeAccess(acc.user, true, nil); err != nil {
			t.Fatal(err)
		}
		initReq := httptest.NewRequest(http.MethodPost, "http://parent.example"+target+"?upload_stage=init", strings.NewReader(`{"size":16,"filename":"a.crt","fields":{"alias":"ca"}}`))
		initReq.Header.Set("Content-Type", "application/json")
		initReq.SetBasicAuth(acc.user, acc.pass)
		initRec := httptest.NewRecorder()
		parentHandler.ServeHTTP(initRec, initReq)
		if initRec.Code != http.StatusForbidden {
			t.Fatalf("%s staged init = %d %s, want 403", acc.role, initRec.Code, initRec.Body.String())
		}

		var mpBuf bytes.Buffer
		mpForm := multipart.NewWriter(&mpBuf)
		_ = mpForm.WriteField("alias", "ca")
		part, _ := mpForm.CreateFormFile("file", "a.crt")
		_, _ = part.Write([]byte("crt"))
		_ = mpForm.Close()
		mpReq := httptest.NewRequest(http.MethodPost, "http://parent.example"+target, &mpBuf)
		mpReq.Header.Set("Content-Type", mpForm.FormDataContentType())
		mpReq.SetBasicAuth(acc.user, acc.pass)
		mpRec := httptest.NewRecorder()
		parentHandler.ServeHTTP(mpRec, mpReq)
		if mpRec.Code != http.StatusForbidden {
			t.Fatalf("%s direct POST = %d %s, want 403", acc.role, mpRec.Code, mpRec.Body.String())
		}
	}
	if rejectedStagedInits.Load() != 0 || multipartPosts.Load() != 0 {
		t.Fatalf("forbidden parent requests reached child: rejectedInit=%d multipart=%d", rejectedStagedInits.Load(), multipartPosts.Load())
	}

	state := parentAPI.children.get(view.ID)
	if state == nil {
		t.Fatal("missing child state")
	}

	doParent := func(url string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://parent.example"+url, bytes.NewReader(body))
		r.SetBasicAuth("admin", "parent-admin-password")
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		parentHandler.ServeHTTP(rec, r)
		return rec
	}

	uploadViaParent := func(alias, password string) {
		t.Helper()
		initBody, _ := json.Marshal(map[string]any{
			"size":     len(crtBytes),
			"filename": "deepseek.crt",
			"fields": map[string]string{
				"alias":          alias,
				"store_password": password,
			},
		})
		initRec := doParent(target+"?upload_stage=init", initBody, map[string]string{"Content-Type": "application/json"})
		if initRec.Code != http.StatusCreated {
			t.Fatalf("parent init = %d %s", initRec.Code, initRec.Body.String())
		}
		var created struct {
			UploadID string `json:"upload_id"`
		}
		if err := json.Unmarshal(initRec.Body.Bytes(), &created); err != nil || created.UploadID == "" {
			t.Fatalf("parent init decode: %+v (%v)", created, err)
		}
		chunkRec := doParent(target+"?upload_stage=chunk", crtBytes, map[string]string{
			"Content-Type":           "application/octet-stream",
			"X-JarPilot-Upload-ID":   created.UploadID,
			"X-JarPilot-Chunk-Index": "0",
		})
		if chunkRec.Code != http.StatusOK {
			t.Fatalf("parent chunk = %d %s", chunkRec.Code, chunkRec.Body.String())
		}
		finalRec := doParent(target, nil, map[string]string{
			"X-JarPilot-Staged-Upload": created.UploadID,
		})
		if finalRec.Code != http.StatusOK {
			t.Fatalf("parent final = %d %s", finalRec.Code, finalRec.Body.String())
		}
	}

	// 1. Legacy child (<= 0.67.4): rejects upload_stage=init with 404, parent falls back to multipart.
	uploadViaParent("deepseek-legacy", "ChildSecretPass!1")
	if rejectedStagedInits.Load() != 1 || multipartPosts.Load() != 1 {
		t.Fatalf("legacy fallback counts: rejectedInit=%d multipart=%d", rejectedStagedInits.Load(), multipartPosts.Load())
	}
	if got := state.transfers.Load(); got != 0 {
		t.Fatalf("legacy fallback leaked child transfer counter: %d", got)
	}
	mu.Lock()
	if len(seen) != 1 || seen[0].Name != "jdk17" || seen[0].Alias != "deepseek-legacy" || seen[0].StorePassword != "ChildSecretPass!1" ||
		seen[0].Size != int64(len(crtBytes)) || seen[0].SHA256 != wantSHA || !bytes.Equal(childReceivedBytes, crtBytes) {
		mu.Unlock()
		t.Fatalf("legacy child Agent payload = %+v", seen)
	}
	mu.Unlock()

	// 2. Upgraded child (0.68.1+): accepts upload_stage=init directly without multipart fallback.
	legacyChild.Store(false)
	uploadViaParent("deepseek-modern", "ChildSecretPass!2")
	if rejectedStagedInits.Load() != 1 || multipartPosts.Load() != 1 {
		t.Fatalf("modern child unexpectedly used fallback: rejectedInit=%d multipart=%d", rejectedStagedInits.Load(), multipartPosts.Load())
	}
	if got := state.transfers.Load(); got != 0 {
		t.Fatalf("modern child staged upload leaked transfer counter: %d", got)
	}
	mu.Lock()
	if len(seen) != 2 || seen[1].Alias != "deepseek-modern" || seen[1].StorePassword != "ChildSecretPass!2" || seen[1].SHA256 != wantSHA {
		mu.Unlock()
		t.Fatalf("modern child Agent payload = %+v", seen)
	}
	mu.Unlock()

	for _, dir := range []string{parentPaths.UploadsDir(), childPaths.UploadsDir()} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("uploads dir %s not cleaned: %v %v", dir, entries, err)
		}
	}
	if auditRec := basicRequest(t, parentHandler, http.MethodGet, "/api/audit?n=50", "admin", "parent-admin-password", nil); strings.Contains(auditRec.Body.String(), "ChildSecretPass") {
		t.Fatalf("parent audit leaked child store_password: %s", auditRec.Body.String())
	}
}
