package server

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"jarpilot/internal/proto"
)

func buildSysPkgMultipart(t *testing.T, filename string, content []byte) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("filename", filename); err != nil {
		t.Fatal(err)
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), buf.Bytes()
}

func TestSystemPackagesPermissionsAndCapabilities(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", ViewerPassword: "viewer-password-123", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []roleDefinition{
		{ID: "custom_exec", Name: "自定义终端", Base: "viewer", Menus: []string{"machines"}, Actions: []string{"machine.terminal"}},
		{ID: "no_exec", Name: "移除终端的管理员", Base: "manager", Menus: []string{"machines"}, Actions: []string{"machine.group"}},
	} {
		if err := accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []struct{ name, role string }{
		{"manager1", "manager"},
		{"operator1", "operator"},
		{"developer1", "developer"},
		{"viewer1", "viewer"},
		{"executor", "custom_exec"},
		{"noexec", "no_exec"},
	} {
		if err := accounts.create(u.name, u.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(u.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}

	hub := NewHub(cfg.Token, paths.NodesFile())
	var mu sync.Mutex
	var calledActions []string
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(msg *proto.Message) error {
		mu.Lock()
		calledActions = append(calledActions, msg.Action)
		mu.Unlock()
		data := `{}`
		switch msg.Action {
		case proto.ActionSystemPkgInfo:
			data = `{"supported":true,"os":"linux","arch":"amd64","machine_arch":"x86_64","os_name":"Rocky Linux","os_version":"9.3","managers":["dnf","rpm"]}`
		case proto.ActionSystemPkgPreflight:
			data = `{"batch_id":"b1","state":"preflight_ready","total_packages":1}`
		case proto.ActionSystemPkgInstall:
			data = `{"batch_id":"b1","state":"installing","total_packages":1}`
		case proto.ActionSystemPkgOutput:
			data = `{"batch_id":"b1","state":"succeeded","offset":5,"done":true,"exit_code":0}`
		case proto.ActionSystemPkgCancel:
			data = `{"result":"ok"}`
		}
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[msg.ID]
			delete(conn.pending, msg.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{OK: true, Data: json.RawMessage(data)}
			}
		}()
		return nil
	}
	hub.nodes["n"] = &nodeEntry{
		info: proto.NodeInfo{ID: "n", Name: "linux-01", OS: "linux", Arch: "amd64", SystemPackages: true, ControlFiles: true},
		conn: conn,
	}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)

	send := func(user, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://console.example"+path, bytes.NewReader(body))
		pw := "test-password-123"
		if user == "admin" {
			pw = cfg.UIPassword
		}
		r.SetBasicAuth(user, pw)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Verify NodeView exposes system_packages.
	nodesResp := send("admin", http.MethodGet, "/api/nodes", "", nil)
	if nodesResp.Code != http.StatusOK || !strings.Contains(nodesResp.Body.String(), `"system_packages":true`) {
		t.Fatalf("GET /api/nodes missing system_packages: %d %s", nodesResp.Code, nodesResp.Body.String())
	}

	mpType, mpBody := buildSysPkgMultipart(t, "deps.tar.gz", []byte("fake-archive-bytes"))
	endpoints := []struct {
		method      string
		path        string
		contentType string
		body        []byte
	}{
		{http.MethodGet, "/api/nodes/n/system-packages", "", nil},
		{http.MethodPost, "/api/nodes/n/system-packages/preflight", mpType, mpBody},
		{http.MethodPost, "/api/nodes/n/system-packages/install", "application/json", []byte(`{"batch_id":"b1"}`)},
		{http.MethodGet, "/api/nodes/n/system-packages/output?batch_id=b1&offset=0&wait=1", "", nil},
		{http.MethodPost, "/api/nodes/n/system-packages/cancel", "application/json", []byte(`{"batch_id":"b1"}`)},
	}

	// Denied roles must get 403 and never reach the Agent.
	for _, user := range []string{"viewer1", "operator1", "developer1", "noexec"} {
		for _, ep := range endpoints {
			if got := send(user, ep.method, ep.path, ep.contentType, ep.body); got.Code != http.StatusForbidden {
				t.Fatalf("%s %s %s: got %d, want 403 (%s)", user, ep.method, ep.path, got.Code, got.Body.String())
			}
		}
	}
	mu.Lock()
	if len(calledActions) != 0 {
		t.Fatalf("unauthorized requests reached Agent: %v", calledActions)
	}
	mu.Unlock()

	// Allowed roles: admin, manager, and viewer-base custom role granted machine.terminal.
	for _, user := range []string{"admin", "manager1", "executor"} {
		for _, ep := range endpoints {
			got := send(user, ep.method, ep.path, ep.contentType, ep.body)
			if got.Code != http.StatusOK {
				t.Fatalf("%s %s %s: got %d, want 200 (%s)", user, ep.method, ep.path, got.Code, got.Body.String())
			}
		}
	}

	// Invalid request parameters return 400.
	badMPType, badMPBody := buildSysPkgMultipart(t, "chrome.rpm", []byte("not-archive"))
	if got := send("admin", http.MethodPost, "/api/nodes/n/system-packages/preflight", badMPType, badMPBody); got.Code != http.StatusBadRequest {
		t.Fatalf("bare .rpm upload: got %d, want 400", got.Code)
	}
	for _, body := range []string{`{}`, `{"batch_id":" "}`, `{"batch_id":"b1","extra":1}`} {
		if got := send("admin", http.MethodPost, "/api/nodes/n/system-packages/install", "application/json", []byte(body)); got.Code != http.StatusBadRequest {
			t.Fatalf("invalid install body %q: got %d, want 400", body, got.Code)
		}
	}
	for _, query := range []string{"", "?offset=0&wait=1", "?batch_id=b1&offset=-1", "?batch_id=b1&wait=21", "?batch_id=b1&wait=-1"} {
		if got := send("admin", http.MethodGet, "/api/nodes/n/system-packages/output"+query, "", nil); got.Code != http.StatusBadRequest {
			t.Fatalf("invalid output query %q: got %d, want 400", query, got.Code)
		}
	}

	// Old Agent without SystemPackages returns 409 Conflict.
	hub.mu.Lock()
	hub.nodes["n"].info.SystemPackages = false
	hub.mu.Unlock()
	for _, ep := range endpoints {
		if got := send("admin", ep.method, ep.path, ep.contentType, ep.body); got.Code != http.StatusConflict {
			t.Fatalf("old Agent %s %s: got %d, want 409", ep.method, ep.path, got.Code)
		}
	}

	// Offline node returns 409 Conflict.
	hub.mu.Lock()
	hub.nodes["n"].info.SystemPackages = true
	hub.nodes["n"].conn = nil
	hub.mu.Unlock()
	if got := send("admin", http.MethodGet, "/api/nodes/n/system-packages", "", nil); got.Code != http.StatusConflict {
		t.Fatalf("offline Agent: got %d, want 409", got.Code)
	}

	// Invisible node returns 404 NotFound.
	hub.mu.Lock()
	hub.nodes["n"].conn = conn
	hub.mu.Unlock()
	if err := accounts.setNodeAccess("executor", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := send("executor", http.MethodGet, "/api/nodes/n/system-packages", "", nil); got.Code != http.StatusNotFound {
		t.Fatalf("hidden node: got %d, want 404", got.Code)
	}
}

func TestSystemPackagesPreflightMultipartAndStagedUpload(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "admin-password-123", Token: "token"}
	hub := NewHub(cfg.Token, paths.NodesFile())

	var receivedMu sync.Mutex
	var preflights []proto.SystemPkgPreflightPayload
	var conn *agentConn
	conn = &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(msg *proto.Message) error {
		if msg.Action != proto.ActionSystemPkgPreflight {
			t.Errorf("unexpected action %s", msg.Action)
		}
		var p proto.SystemPkgPreflightPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			t.Errorf("unmarshal preflight: %v", err)
		}
		// Verify the granted control file is readable during preflight.
		reqBytes, _ := json.Marshal(proto.FileChunkRequest{
			TransferID: p.TransferID,
			FileID:     p.FileID,
			Offset:     0,
		})
		fileResp := conn.fileResponse(&proto.Message{Type: proto.TypeFileRequest, Payload: reqBytes})
		if !fileResp.OK {
			t.Errorf("control file read failed: %s", fileResp.Error)
		}
		receivedMu.Lock()
		preflights = append(preflights, p)
		receivedMu.Unlock()

		respData := `{"batch_id":"batch-up","state":"preflight_ready","archive_name":` + jsonText(p.Filename) + `,"format":"rpm","tool":"dnf","total_packages":2}`
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[msg.ID]
			delete(conn.pending, msg.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{OK: true, Data: json.RawMessage(respData)}
			}
		}()
		return nil
	}
	hub.nodes["n"] = &nodeEntry{
		info: proto.NodeInfo{ID: "n", OS: "linux", SystemPackages: true, ControlFiles: true},
		conn: conn,
	}
	h := NewHandler(hub, cfg, paths, nil)

	// 1. Direct multipart upload (.tgz).
	rawArchive := []byte("tgz-archive-payload-12345")
	sum := sha256.Sum256(rawArchive)
	wantSHA := hex.EncodeToString(sum[:])
	mpType, mpBody := buildSysPkgMultipart(t, "BrowserDeps.TGZ", rawArchive)
	req := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/system-packages/preflight", bytes.NewReader(mpBody))
	req.SetBasicAuth("admin", cfg.UIPassword)
	req.Header.Set("Content-Type", mpType)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart preflight: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Staged chunked upload (.zip).
	stagedData := bytes.Repeat([]byte("z"), stagedChunkSize+37)
	stagedSum := sha256.Sum256(stagedData)
	wantStagedSHA := hex.EncodeToString(stagedSum[:])
	initBody, _ := json.Marshal(map[string]any{
		"size":     len(stagedData),
		"filename": "offline-debs.zip",
		"fields":   map[string]string{"filename": "offline-debs.zip"},
	})
	initReq := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/system-packages/preflight?upload_stage=init", bytes.NewReader(initBody))
	initReq.SetBasicAuth("admin", cfg.UIPassword)
	initReq.Header.Set("Content-Type", "application/json")
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusCreated {
		t.Fatalf("staged init: %d %s", initRec.Code, initRec.Body.String())
	}
	var created struct {
		UploadID string `json:"upload_id"`
		Chunks   int    `json:"chunks"`
	}
	if err := json.Unmarshal(initRec.Body.Bytes(), &created); err != nil || created.Chunks != 2 {
		t.Fatalf("staged init decode: %+v %v", created, err)
	}
	for idx, slice := range [][]byte{stagedData[:stagedChunkSize], stagedData[stagedChunkSize:]} {
		cReq := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/system-packages/preflight?upload_stage=chunk", bytes.NewReader(slice))
		cReq.SetBasicAuth("admin", cfg.UIPassword)
		cReq.Header.Set("Content-Type", "application/octet-stream")
		cReq.Header.Set("X-JarPilot-Upload-ID", created.UploadID)
		cReq.Header.Set("X-JarPilot-Chunk-Index", strconv.Itoa(idx))
		cRec := httptest.NewRecorder()
		h.ServeHTTP(cRec, cReq)
		if cRec.Code != http.StatusOK {
			t.Fatalf("staged chunk %d: %d %s", idx, cRec.Code, cRec.Body.String())
		}
	}
	commitReq := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/system-packages/preflight", nil)
	commitReq.SetBasicAuth("admin", cfg.UIPassword)
	commitReq.Header.Set("X-JarPilot-Staged-Upload", created.UploadID)
	commitRec := httptest.NewRecorder()
	h.ServeHTTP(commitRec, commitReq)
	if commitRec.Code != http.StatusOK {
		t.Fatalf("staged preflight commit: %d %s", commitRec.Code, commitRec.Body.String())
	}

	receivedMu.Lock()
	defer receivedMu.Unlock()
	if len(preflights) != 2 {
		t.Fatalf("expected 2 preflights, got %d", len(preflights))
	}
	if preflights[0].Filename != "BrowserDeps.TGZ" || preflights[0].Size != int64(len(rawArchive)) || preflights[0].SHA256 != wantSHA || preflights[0].TransferID == "" {
		t.Fatalf("first preflight payload: %+v", preflights[0])
	}
	if preflights[1].Filename != "offline-debs.zip" || preflights[1].Size != int64(len(stagedData)) || preflights[1].SHA256 != wantStagedSHA || preflights[1].TransferID == "" {
		t.Fatalf("second preflight payload: %+v", preflights[1])
	}

	// Temporary uploaded files on the Server must be cleaned up.
	entries, err := os.ReadDir(paths.UploadsDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected uploads dir to be empty after preflights, found %d files", len(entries))
	}
}

func TestSystemPackagesInstallHoldsMutationGateAndWritesAudit(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "admin-password-123", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewHub(cfg.Token, paths.NodesFile())

	const batchID = "batch-8899aabb"
	watcherStarted := make(chan struct{})
	var watcherOnce sync.Once
	finishInstall := make(chan struct{})
	failNextInstall := false
	var stateMu sync.Mutex

	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(msg *proto.Message) error {
		switch msg.Action {
		case proto.ActionSystemPkgInfo:
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[msg.ID]
				delete(conn.pending, msg.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"supported":true,"os":"linux","arch":"amd64"}`)}
				}
			}()
		case proto.ActionSystemPkgPreflight:
			view := proto.SystemPkgBatchView{
				BatchID:       batchID,
				State:         "preflight_ready",
				ArchiveName:   "chromium-offline.tar.gz",
				Format:        "rpm",
				Tool:          "dnf",
				TotalPackages: 2,
				NewPackages: []proto.SystemPkgItem{
					{Name: "chromium", Version: "120.0.1-1.el9", Arch: "x86_64"},
				},
				UpgradePackages: []proto.SystemPkgItem{
					{Name: "nss", Version: "3.90.0-4.el9", CurrentVersion: "3.79.0-1.el9", Arch: "x86_64"},
				},
			}
			raw, _ := json.Marshal(view)
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[msg.ID]
				delete(conn.pending, msg.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{OK: true, Data: raw}
				}
			}()
		case proto.ActionSystemPkgInstall:
			stateMu.Lock()
			shouldFail := failNextInstall
			stateMu.Unlock()
			if shouldFail {
				go func() {
					conn.pendingMu.Lock()
					ch := conn.pending[msg.ID]
					delete(conn.pending, msg.ID)
					conn.pendingMu.Unlock()
					if ch != nil {
						ch <- &proto.Message{OK: false, Error: "预检批次已过期"}
					}
				}()
				return nil
			}
			view := proto.SystemPkgBatchView{
				BatchID:       batchID,
				State:         "installing",
				ArchiveName:   "chromium-offline.tar.gz",
				Format:        "rpm",
				Tool:          "dnf",
				TotalPackages: 2,
				NewPackages: []proto.SystemPkgItem{
					{Name: "chromium", Version: "120.0.1-1.el9", Arch: "x86_64"},
				},
				UpgradePackages: []proto.SystemPkgItem{
					{Name: "nss", Version: "3.90.0-4.el9", CurrentVersion: "3.79.0-1.el9", Arch: "x86_64"},
				},
			}
			raw, _ := json.Marshal(view)
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[msg.ID]
				delete(conn.pending, msg.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{OK: true, Data: raw}
				}
			}()
		case proto.ActionSystemPkgOutput:
			var p proto.SystemPkgOutputPayload
			_ = json.Unmarshal(msg.Payload, &p)
			if p.Offset == systemPkgEndOffset {
				watcherOnce.Do(func() { close(watcherStarted) })
				go func() {
					<-finishInstall
					out := proto.SystemPkgOutputResult{
						BatchID:  batchID,
						State:    "succeeded",
						Offset:   128,
						Done:     true,
						ExitCode: 0,
						Batch: &proto.SystemPkgBatchView{
							BatchID: batchID,
							State:   "succeeded",
							ChangedPackages: []proto.SystemPkgItem{
								{Name: "chromium", Version: "120.0.1-1.el9", Arch: "x86_64"},
								{Name: "nss", Version: "3.90.0-4.el9", CurrentVersion: "3.79.0-1.el9", Arch: "x86_64"},
							},
							Executables: []string{"/usr/bin/chromium-browser"},
						},
					}
					raw, _ := json.Marshal(out)
					conn.pendingMu.Lock()
					ch := conn.pending[msg.ID]
					delete(conn.pending, msg.ID)
					conn.pendingMu.Unlock()
					if ch != nil {
						ch <- &proto.Message{OK: true, Data: raw}
					}
				}()
				return nil
			}
			// Regular UI output read while installing.
			go func() {
				out := proto.SystemPkgOutputResult{
					BatchID: batchID,
					State:   "installing",
					Data:    "Installing : chromium-120.0.1-1.el9.x86_64\n",
					Offset:  43,
					Done:    false,
				}
				raw, _ := json.Marshal(out)
				conn.pendingMu.Lock()
				ch := conn.pending[msg.ID]
				delete(conn.pending, msg.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{OK: true, Data: raw}
				}
			}()
		}
		return nil
	}

	hub.nodes["n"] = &nodeEntry{
		info: proto.NodeInfo{ID: "n", Name: "prod-linux", OS: "linux", SystemPackages: true, ControlFiles: true, PreserveUpgrade: true},
		conn: conn,
	}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)

	// 1. Failed install must immediately release beginNodeMutation.
	stateMu.Lock()
	failNextInstall = true
	stateMu.Unlock()
	failRec := basicRequest(t, h, http.MethodPost, "/api/nodes/n/system-packages/install", "admin", cfg.UIPassword, []byte(`{"batch_id":"`+batchID+`"}`))
	if failRec.Code != http.StatusBadGateway {
		t.Fatalf("expected failed install 502, got %d", failRec.Code)
	}
	relCheck, err := hub.reserveNodeUpgrade("n")
	if err != nil {
		t.Fatalf("failed install leaked node mutation lock: %v", err)
	}
	relCheck()

	// 2. Preflight upload.
	stateMu.Lock()
	failNextInstall = false
	stateMu.Unlock()
	mpType, mpBody := buildSysPkgMultipart(t, "chromium-offline.tar.gz", []byte("archive-content"))
	pfReq := httptest.NewRequest(http.MethodPost, "http://parent.example/api/nodes/n/system-packages/preflight", bytes.NewReader(mpBody))
	pfReq.SetBasicAuth("admin", cfg.UIPassword)
	pfReq.Header.Set("Content-Type", mpType)
	pfRec := httptest.NewRecorder()
	h.ServeHTTP(pfRec, pfReq)
	if pfRec.Code != http.StatusOK {
		t.Fatalf("preflight: %d %s", pfRec.Code, pfRec.Body.String())
	}

	// 3. Start background install: returns immediately, holds beginNodeMutation while running.
	instRec := basicRequest(t, h, http.MethodPost, "/api/nodes/n/system-packages/install", "admin", cfg.UIPassword, []byte(`{"batch_id":"`+batchID+`"}`))
	if instRec.Code != http.StatusOK {
		t.Fatalf("install start: %d %s", instRec.Code, instRec.Body.String())
	}

	select {
	case <-watcherStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("background install watcher did not start")
	}

	// While installing in background, Agent upgrade reservation must be denied!
	if _, err := hub.reserveNodeUpgrade("n"); err == nil {
		t.Fatal("Agent upgrade succeeded while system packages were still installing")
	}

	// Read-only status and streaming output polling must not be blocked!
	if infoRec := basicRequest(t, h, http.MethodGet, "/api/nodes/n/system-packages", "admin", cfg.UIPassword, nil); infoRec.Code != http.StatusOK {
		t.Fatalf("GET system-packages during install: %d", infoRec.Code)
	}
	outRec := basicRequest(t, h, http.MethodGet, "/api/nodes/n/system-packages/output?batch_id="+batchID+"&offset=0&wait=1", "admin", cfg.UIPassword, nil)
	if outRec.Code != http.StatusOK || !strings.Contains(outRec.Body.String(), "Installing : chromium") {
		t.Fatalf("GET output during install: %d %s", outRec.Code, outRec.Body.String())
	}

	// 4. Signal background install completion -> watcher writes END audit and releases mutation lock.
	close(finishInstall)

	var entries []AuditEntry
	var endEntry *AuditEntry
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		auditRec := basicRequest(t, h, http.MethodGet, "/api/audit?n=50", "admin", cfg.UIPassword, nil)
		var out struct {
			Entries []AuditEntry `json:"entries"`
		}
		if auditRec.Code == http.StatusOK && json.Unmarshal(auditRec.Body.Bytes(), &out) == nil {
			entries = out.Entries
			for i := range entries {
				if entries[i].Method == "END" && entries[i].Path == "/api/nodes/n/system-packages/install" && entries[i].CommandID == batchID {
					endEntry = &entries[i]
					break
				}
			}
			if endEntry != nil {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if endEntry == nil {
		t.Fatalf("END audit entry never written; entries=%+v", entries)
	}

	// Mutation lock must also be released once Done is observed (wait briefly for defer release()).
	var upgradeRelease func()
	for time.Now().Before(deadline) {
		var rErr error
		upgradeRelease, rErr = hub.reserveNodeUpgrade("n")
		if rErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if upgradeRelease == nil {
		t.Fatal("beginNodeMutation was not released after background install finished")
	}

	// While node is reserved for Agent upgrade, mutating system-package endpoints are rejected with 409, while reads still pass.
	if got := basicRequest(t, h, http.MethodPost, "/api/nodes/n/system-packages/install", "admin", cfg.UIPassword, []byte(`{"batch_id":"`+batchID+`"}`)); got.Code != http.StatusConflict {
		t.Fatalf("install during Agent upgrade: got %d, want 409", got.Code)
	}
	pfReq2 := httptest.NewRequest(http.MethodPost, "http://parent.example/api/nodes/n/system-packages/preflight", bytes.NewReader(mpBody))
	pfReq2.SetBasicAuth("admin", cfg.UIPassword)
	pfReq2.Header.Set("Content-Type", mpType)
	pfRec2 := httptest.NewRecorder()
	h.ServeHTTP(pfRec2, pfReq2)
	if pfRec2.Code != http.StatusConflict {
		t.Fatalf("preflight during Agent upgrade: got %d, want 409", pfRec2.Code)
	}
	if got := basicRequest(t, h, http.MethodGet, "/api/nodes/n/system-packages", "admin", cfg.UIPassword, nil); got.Code != http.StatusOK {
		t.Fatalf("read info during Agent upgrade: got %d, want 200", got.Code)
	}
	upgradeRelease()

	// 5. Verify audit entries for preflight, install start, and install END.
	var preflightEntry, startEntry *AuditEntry
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Method == http.MethodPost && e.Path == "/api/nodes/n/system-packages/preflight":
			preflightEntry = e
		case e.Method == http.MethodPost && e.Path == "/api/nodes/n/system-packages/install" && e.Status == http.StatusOK:
			startEntry = e
		}
	}
	if preflightEntry == nil || preflightEntry.CommandID != batchID || !strings.Contains(preflightEntry.Result, "chromium-120.0.1-1.el9") || !strings.Contains(preflightEntry.Result, "nss-3.90.0-4.el9 (原 3.79.0-1.el9)") {
		t.Fatalf("unexpected preflight audit entry: %+v", preflightEntry)
	}
	if startEntry == nil || startEntry.CommandID != batchID || !strings.Contains(startEntry.Result, "新装 1 个、升级 1 个：chromium-120.0.1-1.el9, nss-3.90.0-4.el9 (原 3.79.0-1.el9)") {
		t.Fatalf("unexpected install start audit entry: %+v", startEntry)
	}
	if endEntry.Exit == nil || endEntry.Exit.Code != 0 || !strings.Contains(endEntry.Result, "安装成功，实际变更 2 个包：chromium-120.0.1-1.el9, nss-3.90.0-4.el9 (原 3.79.0-1.el9)") {
		t.Fatalf("unexpected install END audit entry: %+v", endEntry)
	}
}

func buildMinimalTestDEB(t *testing.T, pkgName, version, arch string, payload []byte) []byte {
	t.Helper()
	controlText := fmt.Sprintf("Package: %s\nVersion: %s\nArchitecture: %s\nMaintainer: test@example.com\nDescription: test package\n", pkgName, version, arch)
	var ctrlTar bytes.Buffer
	tw := tar.NewWriter(&ctrlTar)
	if err := tw.WriteHeader(&tar.Header{Name: "./control", Mode: 0o644, Size: int64(len(controlText)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(controlText)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var ctrlGz bytes.Buffer
	gw := gzip.NewWriter(&ctrlGz)
	if _, err := gw.Write(ctrlTar.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}

	writeArMember := func(out *bytes.Buffer, name string, data []byte) {
		var hdr [60]byte
		for i := range hdr {
			hdr[i] = ' '
		}
		copy(hdr[0:16], name)
		copy(hdr[16:28], "0")
		copy(hdr[28:34], "0")
		copy(hdr[34:40], "0")
		copy(hdr[40:48], "100644")
		copy(hdr[48:58], strconv.Itoa(len(data)))
		hdr[58] = 0x60
		hdr[59] = '\n'
		out.Write(hdr[:])
		out.Write(data)
		if len(data)%2 == 1 {
			out.WriteByte('\n')
		}
	}

	var ar bytes.Buffer
	ar.WriteString("!<arch>\n")
	writeArMember(&ar, "debian-binary", []byte("2.0\n"))
	writeArMember(&ar, "control.tar.gz", ctrlGz.Bytes())
	writeArMember(&ar, "data.tar.gz", payload)
	return ar.Bytes()
}

func buildTestDebTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	gw, err := gzip.NewWriterLevel(&out, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gw)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestSystemPackagesRealEncryptedWSStagedUploadEndToEnd(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "admin-secret-password", Token: "shared-e2e-token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	handler := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	srv := httptest.NewServer(handler)
	defer srv.Close()

	// Connect simulated Linux Agent over real encrypted WebSocket (/ws/agent + HMAC + SecureConn).
	const nodeID = "e2e-linux-01"
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/agent"
	wsHeader := http.Header{"X-JarPilot-Auth": {"hmac-v1"}}
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeader)
	if err != nil {
		t.Fatalf("dial /ws/agent: %v", err)
	}
	defer ws.Close()
	ws.SetReadLimit(proto.MaxMessageSize + 4096)
	rawStream := proto.NewWSStreamConn(ws)
	reader, masterKey, err := proto.TCPClientAuthWithKey(rawStream, cfg.Token)
	if err != nil {
		t.Fatalf("TCPClientAuthWithKey: %v", err)
	}
	regMsg, _ := json.Marshal(proto.Message{
		Type: proto.TypeRegister,
		Node: &proto.NodeInfo{
			ID:               nodeID,
			Name:             "ubuntu-prod-01",
			OS:               "linux",
			Arch:             "amd64",
			Version:          "0.68.1",
			ControlFiles:     true,
			EncryptedControl: true,
			SystemPackages:   true,
			TerminalExec:     true,
		},
	})
	if _, err := rawStream.Write(append(regMsg, '\n')); err != nil {
		t.Fatal(err)
	}
	ackLine, err := proto.ReadLine(reader, proto.MaxMessageSize)
	if err != nil {
		t.Fatalf("read secure ack: %v", err)
	}
	var ack proto.Message
	if json.Unmarshal(ackLine, &ack) != nil || ack.Type != proto.TypeSecureAck || ack.Proof != proto.SecureAckMAC(masterKey) {
		t.Fatalf("invalid secure ack: %s", string(ackLine))
	}
	secureConn := proto.NewSecureConn(proto.NewBufferedConn(rawStream, reader), masterKey, true)
	defer secureConn.Close()
	secureReader := bufio.NewReaderSize(secureConn, 4096)

	var writeMu sync.Mutex
	sendFrame := func(m *proto.Message) error {
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = secureConn.Write(append(b, '\n'))
		return err
	}

	fileRespCh := make(map[string]chan *proto.Message)
	var fileRespMu sync.Mutex

	// Simulated Agent state across preflight -> install -> output -> watcher END.
	var agentMu sync.Mutex
	const batchID = "e2e-batch-001"
	const missingBatchID = "e2e-batch-missing"
	var downloadedDebCount int
	var streamLines = []string{
		"$ apt-get install -y --no-download -- ./0001_chrome.deb ./0002_libc6.deb\n",
		"Preparing to unpack .../0002_libc6.deb ...\n",
		"Setting up google-chrome-stable (120.0.6099.109-1) ...\n",
	}
	streamBuf := strings.Join(streamLines, "")
	installDone := make(chan struct{})

	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		for {
			line, err := proto.ReadLine(secureReader, proto.MaxMessageSize)
			if err != nil {
				return
			}
			var msg proto.Message
			if json.Unmarshal(line, &msg) != nil {
				continue
			}
			if msg.Type == proto.TypeFileResponse {
				fileRespMu.Lock()
				ch := fileRespCh[msg.ID]
				delete(fileRespCh, msg.ID)
				fileRespMu.Unlock()
				if ch != nil {
					ch <- &msg
				}
				continue
			}
			if msg.Type != proto.TypeReq {
				continue
			}
			go func(req proto.Message) {
				replyOK := func(v any) {
					raw, _ := json.Marshal(v)
					_ = sendFrame(&proto.Message{Type: proto.TypeResp, ID: req.ID, OK: true, Data: raw})
				}
				replyErr := func(errText string) {
					_ = sendFrame(&proto.Message{Type: proto.TypeResp, ID: req.ID, OK: false, Error: errText})
				}

				switch req.Action {
				case proto.ActionSystemPkgInfo:
					replyOK(proto.SystemPkgInfoResult{
						Supported:     true,
						OS:            "linux",
						Arch:          "amd64",
						MachineArch:   "x86_64",
						OSName:        "Ubuntu",
						OSVersion:     "22.04",
						PackageFamily: "deb",
						Managers:      []string{"apt-get", "dpkg"},
					})

				case proto.ActionSystemPkgPreflight:
					var p proto.SystemPkgPreflightPayload
					if err := json.Unmarshal(req.Payload, &p); err != nil {
						replyErr(err.Error())
						return
					}
					// Pull the entire uploaded archive over the encrypted control channel via TypeFileRequest chunks!
					var received bytes.Buffer
					for offset := int64(0); offset < p.Size; {
						reqID := fmt.Sprintf("f-%d", offset)
						ch := make(chan *proto.Message, 1)
						fileRespMu.Lock()
						fileRespCh[reqID] = ch
						fileRespMu.Unlock()
						fReqRaw, _ := json.Marshal(proto.FileChunkRequest{
							TransferID:  p.TransferID,
							FileID:      p.FileID,
							Offset:      offset,
							Concurrency: 1,
						})
						if err := sendFrame(&proto.Message{Type: proto.TypeFileRequest, ID: reqID, Payload: fReqRaw}); err != nil {
							replyErr(err.Error())
							return
						}
						fResp := <-ch
						if !fResp.OK {
							replyErr("file chunk failed: " + fResp.Error)
							return
						}
						var chunk proto.FileChunk
						if err := json.Unmarshal(fResp.Data, &chunk); err != nil {
							replyErr(err.Error())
							return
						}
						received.Write(chunk.Data)
						offset += int64(len(chunk.Data))
						if chunk.EOF {
							break
						}
					}
					sum := sha256.Sum256(received.Bytes())
					if gotSHA := hex.EncodeToString(sum[:]); gotSHA != p.SHA256 {
						replyErr("sha256 mismatch: got " + gotSHA + " want " + p.SHA256)
						return
					}
					// Unpack tar.gz and verify embedded .deb ar headers.
					gz, err := gzip.NewReader(bytes.NewReader(received.Bytes()))
					if err != nil {
						replyErr("gzip: " + err.Error())
						return
					}
					tr := tar.NewReader(gz)
					debCount := 0
					for {
						hdr, err := tr.Next()
						if err == io.EOF {
							break
						}
						if err != nil {
							replyErr("tar: " + err.Error())
							return
						}
						rawDeb, err := io.ReadAll(tr)
						if err != nil {
							replyErr(err.Error())
							return
						}
						if strings.HasSuffix(hdr.Name, ".deb") {
							if !bytes.HasPrefix(rawDeb, []byte("!<arch>\n")) {
								replyErr("invalid deb magic in " + hdr.Name)
								return
							}
							debCount++
						}
					}
					_ = gz.Close()
					agentMu.Lock()
					downloadedDebCount = debCount
					agentMu.Unlock()

					replyOK(proto.SystemPkgBatchView{
						BatchID:       batchID,
						State:         "preflight_ready",
						ArchiveName:   p.Filename,
						Format:        "deb",
						Tool:          "apt-get",
						TotalPackages: debCount,
						NewPackages: []proto.SystemPkgItem{
							{Name: "google-chrome-stable", Version: "120.0.6099.109-1", Arch: "amd64", File: "google-chrome-stable.deb"},
						},
						UpgradePackages: []proto.SystemPkgItem{
							{Name: "libc6", Version: "2.35-0ubuntu3.8", CurrentVersion: "2.35-0ubuntu3.1", Arch: "amd64", File: "libc6.deb", Core: true},
						},
						CoreWarnings: []string{"将变更系统基础包 libc6（2.35-0ubuntu3.1 -> 2.35-0ubuntu3.8）"},
					})

				case proto.ActionSystemPkgInstall:
					var p proto.SystemPkgInstallPayload
					_ = json.Unmarshal(req.Payload, &p)
					if p.BatchID == missingBatchID {
						replyOK(proto.SystemPkgBatchView{
							BatchID:       missingBatchID,
							State:         "installing",
							TotalPackages: 1,
						})
						return
					}
					replyOK(proto.SystemPkgBatchView{
						BatchID:       batchID,
						State:         "installing",
						ArchiveName:   "chrome-ubuntu-offline.tar.gz",
						Format:        "deb",
						Tool:          "apt-get",
						TotalPackages: 2,
						NewPackages: []proto.SystemPkgItem{
							{Name: "google-chrome-stable", Version: "120.0.6099.109-1", Arch: "amd64"},
						},
						UpgradePackages: []proto.SystemPkgItem{
							{Name: "libc6", Version: "2.35-0ubuntu3.8", CurrentVersion: "2.35-0ubuntu3.1", Arch: "amd64", Core: true},
						},
					})

				case proto.ActionSystemPkgOutput:
					var p proto.SystemPkgOutputPayload
					_ = json.Unmarshal(req.Payload, &p)
					if p.BatchID == missingBatchID {
						replyErr("系统包安装批次不存在")
						return
					}
					if p.Offset == systemPkgEndOffset {
						<-installDone
						replyOK(proto.SystemPkgOutputResult{
							BatchID:  batchID,
							State:    "succeeded",
							Offset:   int64(len(streamBuf)),
							Done:     true,
							ExitCode: 0,
							Batch: &proto.SystemPkgBatchView{
								BatchID: batchID,
								State:   "succeeded",
								ChangedPackages: []proto.SystemPkgItem{
									{Name: "google-chrome-stable", Version: "120.0.6099.109-1", Arch: "amd64"},
									{Name: "libc6", Version: "2.35-0ubuntu3.8", CurrentVersion: "2.35-0ubuntu3.1", Arch: "amd64", Core: true},
								},
								Executables: []string{"/usr/bin/google-chrome-stable"},
							},
						})
						return
					}
					if p.Offset == 0 {
						firstPart := streamLines[0] + streamLines[1]
						replyOK(proto.SystemPkgOutputResult{
							BatchID: batchID,
							State:   "installing",
							Data:    firstPart,
							Offset:  int64(len(firstPart)),
							Done:    false,
						})
						return
					}
					rest := streamBuf[p.Offset:]
					replyOK(proto.SystemPkgOutputResult{
						BatchID:  batchID,
						State:    "succeeded",
						Data:     rest,
						Offset:   int64(len(streamBuf)),
						Done:     true,
						ExitCode: 0,
						Batch: &proto.SystemPkgBatchView{
							BatchID:     batchID,
							State:       "succeeded",
							Executables: []string{"/usr/bin/google-chrome-stable"},
						},
					})
				}
			}(msg)
		}
	}()

	// Wait until the real WebSocket node registration is visible in Hub.
	httpClient := &http.Client{Timeout: 15 * time.Second}
	doHTTP := func(method, path, contentType string, headers map[string]string, body []byte) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("admin", cfg.UIPassword)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, raw
	}

	regDeadline := time.Now().Add(5 * time.Second)
	for {
		resp, raw := doHTTP(http.MethodGet, "/api/nodes/"+nodeID+"/system-packages", "", nil, nil)
		if resp.StatusCode == http.StatusOK && strings.Contains(string(raw), `"supported":true`) {
			break
		}
		if time.Now().After(regDeadline) {
			t.Fatalf("Agent did not come online over encrypted WS: %d %s", resp.StatusCode, string(raw))
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Build an incompressible >550 KiB .tar.gz containing 2 valid .deb packages to exercise multi-chunk upload & multi-chunk WS transfer.
	incompressible := make([]byte, stagedChunkSize+60000)
	rng := uint32(0x9e3779b9)
	for i := range incompressible {
		rng = rng*1664525 + 1013904223
		incompressible[i] = byte(rng >> 24)
	}
	debChrome := buildMinimalTestDEB(t, "google-chrome-stable", "120.0.6099.109-1", "amd64", incompressible)
	debLibc := buildMinimalTestDEB(t, "libc6", "2.35-0ubuntu3.8", "amd64", []byte("libc-payload"))
	tarGzBytes := buildTestDebTarGz(t, map[string][]byte{
		"pkgs/google-chrome-stable.deb": debChrome,
		"pkgs/libc6.deb":                debLibc,
	})
	if len(tarGzBytes) <= stagedChunkSize {
		t.Fatalf("expected compressed archive (%d) > stagedChunkSize (%d)", len(tarGzBytes), stagedChunkSize)
	}

	// 1. Staged upload init -> chunks -> commit preflight.
	initPayload, _ := json.Marshal(map[string]any{
		"size":     len(tarGzBytes),
		"filename": "chrome-ubuntu-offline.tar.gz",
		"fields":   map[string]string{"filename": "chrome-ubuntu-offline.tar.gz"},
	})
	initResp, initRaw := doHTTP(http.MethodPost, "/api/nodes/"+nodeID+"/system-packages/preflight?upload_stage=init", "application/json", nil, initPayload)
	if initResp.StatusCode != http.StatusCreated {
		t.Fatalf("staged init failed: %d %s", initResp.StatusCode, string(initRaw))
	}
	var initOut struct {
		UploadID  string `json:"upload_id"`
		ChunkSize int    `json:"chunk_size"`
		Chunks    int    `json:"chunks"`
	}
	if err := json.Unmarshal(initRaw, &initOut); err != nil || initOut.Chunks < 2 {
		t.Fatalf("unexpected staged init reply: %+v err=%v", initOut, err)
	}
	for idx := 0; idx < initOut.Chunks; idx++ {
		start := idx * initOut.ChunkSize
		end := start + initOut.ChunkSize
		if end > len(tarGzBytes) {
			end = len(tarGzBytes)
		}
		cResp, cRaw := doHTTP(http.MethodPost, "/api/nodes/"+nodeID+"/system-packages/preflight?upload_stage=chunk", "application/octet-stream", map[string]string{
			"X-JarPilot-Upload-ID":   initOut.UploadID,
			"X-JarPilot-Chunk-Index": strconv.Itoa(idx),
		}, tarGzBytes[start:end])
		if cResp.StatusCode != http.StatusOK {
			t.Fatalf("chunk %d failed: %d %s", idx, cResp.StatusCode, string(cRaw))
		}
	}
	pfResp, pfRaw := doHTTP(http.MethodPost, "/api/nodes/"+nodeID+"/system-packages/preflight", "", map[string]string{
		"X-JarPilot-Staged-Upload": initOut.UploadID,
	}, nil)
	if pfResp.StatusCode != http.StatusOK {
		t.Fatalf("preflight commit failed: %d %s", pfResp.StatusCode, string(pfRaw))
	}
	var pfBatch proto.SystemPkgBatchView
	if err := json.Unmarshal(pfRaw, &pfBatch); err != nil || pfBatch.BatchID != batchID || pfBatch.TotalPackages != 2 || len(pfBatch.CoreWarnings) != 1 {
		t.Fatalf("unexpected preflight batch view: %+v err=%v", pfBatch, err)
	}
	agentMu.Lock()
	gotDebs := downloadedDebCount
	agentMu.Unlock()
	if gotDebs != 2 {
		t.Fatalf("Agent unpacked %d debs, want 2", gotDebs)
	}

	// Verify Server uploads directory has zero leftover files.
	if leftovers, err := os.ReadDir(paths.UploadsDir()); err != nil || len(leftovers) != 0 {
		t.Fatalf("expected empty UploadsDir after preflight, got len=%d err=%v", len(leftovers), err)
	}

	// 2. Start install -> stream output chunks -> complete and verify END audit.
	instResp, instRaw := doHTTP(http.MethodPost, "/api/nodes/"+nodeID+"/system-packages/install", "application/json", nil, []byte(`{"batch_id":"`+batchID+`"}`))
	if instResp.StatusCode != http.StatusOK {
		t.Fatalf("install start failed: %d %s", instResp.StatusCode, string(instRaw))
	}

	var streamed strings.Builder
	var offset int64
	for step := 0; step < 5; step++ {
		outResp, outRaw := doHTTP(http.MethodGet, fmt.Sprintf("/api/nodes/%s/system-packages/output?batch_id=%s&offset=%d&wait=1", nodeID, batchID, offset), "", nil, nil)
		if outResp.StatusCode != http.StatusOK {
			t.Fatalf("output poll failed: %d %s", outResp.StatusCode, string(outRaw))
		}
		var out proto.SystemPkgOutputResult
		if err := json.Unmarshal(outRaw, &out); err != nil {
			t.Fatal(err)
		}
		streamed.WriteString(out.Data)
		offset = out.Offset
		if out.Done {
			break
		}
	}
	if streamed.String() != streamBuf {
		t.Fatalf("streamed output mismatch:\ngot:  %q\nwant: %q", streamed.String(), streamBuf)
	}
	close(installDone)

	// Wait for background watcher to write END audit and release mutation gate.
	var foundEnd bool
	waitAudit := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitAudit) {
		_, auditRaw := doHTTP(http.MethodGet, "/api/audit?n=50", "", nil, nil)
		var auditOut struct {
			Entries []AuditEntry `json:"entries"`
		}
		if json.Unmarshal(auditRaw, &auditOut) == nil {
			for _, e := range auditOut.Entries {
				if e.Method == "END" && e.CommandID == batchID && e.Exit != nil && e.Exit.Code == 0 &&
					strings.Contains(e.Result, "google-chrome-stable-120.0.6099.109-1") &&
					strings.Contains(e.Result, "libc6-2.35-0ubuntu3.8 (原 2.35-0ubuntu3.1)") {
					foundEnd = true
					break
				}
			}
		}
		if foundEnd {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !foundEnd {
		t.Fatal("did not observe expected END audit entry for real encrypted WS install")
	}

	// 3. Verify watcher cleanly records unknown END and releases mutation lock if Agent reports batch vanished.
	vanishResp, vanishRaw := doHTTP(http.MethodPost, "/api/nodes/"+nodeID+"/system-packages/install", "application/json", nil, []byte(`{"batch_id":"`+missingBatchID+`"}`))
	if vanishResp.StatusCode != http.StatusOK {
		t.Fatalf("vanish batch install start: %d %s", vanishResp.StatusCode, string(vanishRaw))
	}
	var foundUnknownEnd bool
	waitUnknown := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitUnknown) {
		_, auditRaw := doHTTP(http.MethodGet, "/api/audit?n=50", "", nil, nil)
		var auditOut struct {
			Entries []AuditEntry `json:"entries"`
		}
		if json.Unmarshal(auditRaw, &auditOut) == nil {
			for _, e := range auditOut.Entries {
				if e.Method == "END" && e.CommandID == missingBatchID && e.Exit != nil && e.Exit.Code == -1 && strings.Contains(e.Exit.Unknown, "已不存在") {
					foundUnknownEnd = true
					break
				}
			}
		}
		if foundUnknownEnd {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !foundUnknownEnd {
		t.Fatal("did not observe unknown END audit when batch vanished on Agent")
	}

	_ = ws.Close()
	<-agentDone
}
