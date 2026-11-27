package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func childUpgradeRequest(t *testing.T, h http.Handler, id, user, password string, contents []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	f, err := mw.CreateFormFile("file", "jarpilot-server")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(contents); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://parent.example/api/children/upgrade?id="+id, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.SetBasicAuth(user, password)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestChildServerUpgradeNeedsChildSuperAdmin(t *testing.T) {
	child := newChildFixture(t)
	exe := filepath.Join(child.paths.Base, "current-server")
	if err := os.WriteFile(exe, []byte("old server"), 0o755); err != nil {
		t.Fatal(err)
	}
	contents := bytes.Repeat([]byte("next server"), (5<<20)/11) // several chunks
	var mu sync.Mutex
	var validated []byte
	spawned := 0
	child.api.updater = &ServerUpdater{dataDir: child.paths.Base, exe: exe, mode: "foreground",
		validate: func(path string) (string, error) {
			got, err := os.ReadFile(path)
			mu.Lock()
			validated = got
			mu.Unlock()
			return "0.67.0", err
		},
		spawn:    func(string, *UpgradePlan) error { mu.Lock(); spawned++; mu.Unlock(); return nil },
		schedule: func(func()) {},
	}
	if err := child.api.accounts.create("ops", "operator", "operator-password-123"); err != nil {
		t.Fatal(err)
	}
	parent, handler, _ := newTestController(t, "parent-admin-password")
	var checked []string
	parent.checkServerProgram = func(path, goos, goarch, target string) string {
		mu.Lock()
		checked = append(checked, goos+"/"+goarch)
		mu.Unlock()
		return "" // the placeholder program is the child's validator's to judge
	}
	stop := make(chan struct{})
	defer close(stop)
	parent.children.start(stop)
	save := func(id, user, password string) childServerView {
		body, _ := json.Marshal(map[string]string{"id": id, "name": "下级", "url": child.srv.URL, "username": user, "password": password})
		if id == "" {
			body, _ = json.Marshal(map[string]string{"name": "下级", "url": child.srv.URL, "username": user, "password": password})
		}
		w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", body)
		var view childServerView
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("save child as %s: %d %s", user, w.Code, w.Body.String())
		}
		return view
	}
	// The list tells the page which accounts may upgrade.
	role := func() string {
		w := basicRequest(t, handler, http.MethodGet, "/api/children", "admin", "parent-admin-password", nil)
		var list struct {
			Children []childServerView `json:"children"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Children) != 1 {
			t.Fatalf("children: %d %s", w.Code, w.Body.String())
		}
		return list.Children[0].AccountRole
	}
	ops := save("", "ops", "operator-password-123")
	if got := role(); got != "operator" {
		t.Fatalf("account role = %q, want operator", got)
	}

	// A child account that is not the child's super admin is refused here.
	if w := basicRequest(t, handler, http.MethodGet, "/api/children/upgrade-info?id="+ops.ID, "admin", "parent-admin-password", nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "超级管理员") {
		t.Fatalf("upgrade info with operator account: %d %s", w.Code, w.Body.String())
	}
	if w := childUpgradeRequest(t, handler, ops.ID, "admin", "parent-admin-password", contents); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "超级管理员") {
		t.Fatalf("upgrade with operator account: %d %s", w.Code, w.Body.String())
	}
	// Only this server's super admin may upgrade a child.
	if err := parent.accounts.create("mgr1", "manager", "manager-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := parent.accounts.setNodeAccess("mgr1", true, nil); err != nil {
		t.Fatal(err)
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/children/upgrade-info?id="+ops.ID, "mgr1", "manager-password-123", nil); w.Code != http.StatusForbidden {
		t.Fatalf("manager read upgrade info: %d", w.Code)
	}
	if w := childUpgradeRequest(t, handler, ops.ID, "mgr1", "manager-password-123", contents); w.Code != http.StatusForbidden {
		t.Fatalf("manager upgraded a child: %d", w.Code)
	}
	if w := basicRequest(t, handler, http.MethodGet, "/api/children/upgrade-info?id=00000000", "admin", "parent-admin-password", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown child: %d", w.Code)
	}
	mu.Lock()
	if spawned != 0 || validated != nil {
		t.Fatal("a refused upgrade reached the child")
	}
	mu.Unlock()
	adm := save(ops.ID, "admin", "child-admin-password")
	if got := role(); got != "admin" {
		t.Fatalf("account role after switching to the child's admin = %q", got)
	}

	// With the child's super admin it reaches the child's own upgrade.
	w := basicRequest(t, handler, http.MethodGet, "/api/children/upgrade-info?id="+adm.ID, "admin", "parent-admin-password", nil)
	var info map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &info) != nil || info["os"] != runtime.GOOS || info["arch"] != runtime.GOARCH || info["supported"] != true {
		t.Fatalf("upgrade info: %d %s", w.Code, w.Body.String())
	}
	w = childUpgradeRequest(t, handler, adm.ID, "admin", "parent-admin-password", contents)
	var accepted struct {
		Result     string `json:"result"`
		ID         string `json:"upgrade_id"`
		NewVersion string `json:"new_version"`
	}
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &accepted) != nil || accepted.Result != "updating" || accepted.ID == "" || accepted.NewVersion != "0.67.0" {
		t.Fatalf("upgrade: %d %s", w.Code, w.Body.String())
	}
	mu.Lock()
	if spawned != 1 || !bytes.Equal(validated, contents) {
		t.Fatalf("child received %d bytes, spawned %d", len(validated), spawned)
	}
	if want := runtime.GOOS + "/" + runtime.GOARCH; len(checked) != 1 || checked[0] != want {
		t.Fatalf("parent checked the program for %v, want [%s]", checked, want)
	}
	mu.Unlock()
	w = basicRequest(t, handler, http.MethodGet, "/api/children/upgrade-status?id="+adm.ID, "admin", "parent-admin-password", nil)
	var status map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || status["id"] != accepted.ID || status["state"] != "preparing" {
		t.Fatalf("upgrade status: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), exe) {
		t.Fatal("status exposes the child's paths")
	}
	// A second upgrade while one is running is the child's to refuse.
	if w := childUpgradeRequest(t, handler, adm.ID, "admin", "parent-admin-password", contents); w.Code != http.StatusConflict {
		t.Fatalf("second upgrade: %d %s", w.Code, w.Body.String())
	}
	entries, _ := os.ReadDir(parent.paths.UploadsDir())
	if len(entries) != 0 {
		t.Fatalf("parent kept %d uploaded files", len(entries))
	}
}

// A wrong file is named on the parent and never reaches the child, which
// may be an older version that only says the file is not a Server program.
func TestChildServerUpgradeRejectsWrongFileBeforeForwarding(t *testing.T) {
	child := newChildFixture(t)
	exe := filepath.Join(child.paths.Base, "current-server")
	if err := os.WriteFile(exe, []byte("old server"), 0o755); err != nil {
		t.Fatal(err)
	}
	reached := 0
	child.api.updater = &ServerUpdater{dataDir: child.paths.Base, exe: exe, mode: "foreground",
		validate: func(string) (string, error) { reached++; return "0.67.0", nil },
		spawn:    func(string, *UpgradePlan) error { return nil }, schedule: func(func()) {}}
	parent, handler, _ := newTestController(t, "parent-admin-password")
	stop := make(chan struct{})
	defer close(stop)
	parent.children.start(stop)
	body, _ := json.Marshal(map[string]string{"name": "生产二区", "url": child.srv.URL, "username": "admin", "password": "child-admin-password"})
	w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", body)
	var view childServerView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatalf("save child: %d %s", w.Code, w.Body.String())
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	testProgram, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	want := serverProgramName(runtime.GOOS, runtime.GOARCH)
	for _, tc := range []struct {
		name     string
		contents []byte
		says     string
	}{
		{"zip", append([]byte("PK\x03\x04"), bytes.Repeat([]byte{0}, 64)...), "zip 压缩包"},
		{"gzip", append([]byte{0x1f, 0x8b, 8, 0}, bytes.Repeat([]byte{0}, 64)...), "tar.gz"},
		{"text", []byte("not a program"), "无法识别"},
		{"other Go program", testProgram, "其它 Go 程序"},
	} {
		w := childUpgradeRequest(t, handler, view.ID, "admin", "parent-admin-password", tc.contents)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.says) || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	if reached != 0 {
		t.Fatalf("child validated %d wrong files", reached)
	}
	for _, api := range []*apiServer{parent, child.api} {
		if entries, _ := os.ReadDir(api.paths.UploadsDir()); len(entries) != 0 {
			t.Fatalf("%d uploaded files kept", len(entries))
		}
	}
}

// An older child calls an unreadable program the wrong file; the parent has
// already checked the program and says so instead.
func TestChildServerUpgradeExplainsOldChildRefusal(t *testing.T) {
	child := newChildFixture(t)
	exe := filepath.Join(child.paths.Base, "current-server")
	if err := os.WriteFile(exe, []byte("old server"), 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	refusal := "请选择构建好的 jarpilot-server 二进制，不能上传 Agent、压缩包或其它文件"
	child.api.updater = &ServerUpdater{dataDir: child.paths.Base, exe: exe, mode: "foreground",
		validate: func(string) (string, error) { mu.Lock(); defer mu.Unlock(); return "", errors.New(refusal) },
		spawn:    func(string, *UpgradePlan) error { return nil }, schedule: func(func()) {}}
	parent, handler, _ := newTestController(t, "parent-admin-password")
	parent.checkServerProgram = func(string, string, string, string) string { return "" }
	stop := make(chan struct{})
	defer close(stop)
	parent.children.start(stop)
	body, _ := json.Marshal(map[string]string{"name": "生产二区", "url": child.srv.URL, "username": "admin", "password": "child-admin-password"})
	w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", body)
	var view childServerView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatalf("save child: %d %s", w.Code, w.Body.String())
	}
	w = childUpgradeRequest(t, handler, view.ID, "admin", "parent-admin-password", bytes.Repeat([]byte("server"), 1<<20))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不是选错了文件") || !strings.Contains(w.Body.String(), "下级控制端「生产二区」没能读取") {
		t.Fatalf("old refusal: %d %s", w.Code, w.Body.String())
	}
	// Other refusals pass through unchanged.
	mu.Lock()
	refusal = "新程序身份校验失败"
	mu.Unlock()
	w = childUpgradeRequest(t, handler, view.ID, "admin", "parent-admin-password", []byte("server"))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "新程序身份校验失败") || strings.Contains(w.Body.String(), "不是选错了文件") {
		t.Fatalf("other refusal: %d %s", w.Code, w.Body.String())
	}
	// A child whose antivirus blocks the program: older children reply with
	// the Windows error itself, newer ones explain it without naming a child.
	for _, blocked := range []string{
		`open D:\Tools\jarpilot-server\uploads\37034bccb38086ef.bin: Operation did not complete successfully because the file contains a virus or potentially unwanted software.`,
		`open D:\Tools\jarpilot-server\uploads\37034bccb38086ef.bin: This file contains a virus or potentially unwanted software and cannot be opened. Due to the nature of this virus or potentially unwanted software, the file has been removed from this location.`,
		`open D:\Tools\jarpilot-server\uploads\37034bccb38086ef.bin: 无法成功完成操作，因为文件包含病毒或潜在的垃圾软件。`,
		infectedFile("上传的文件“jarpilot-server-windows-amd64.exe”"),
	} {
		mu.Lock()
		refusal = blocked
		mu.Unlock()
		w = childUpgradeRequest(t, handler, view.ID, "admin", "parent-admin-password", []byte("server"))
		if body := w.Body.String(); w.Code != http.StatusBadRequest || !strings.Contains(body, "下级控制端「生产二区」所在机器的杀毒软件") ||
			!strings.Contains(body, "保护历史记录") || strings.Contains(body, "uploads") {
			t.Fatalf("antivirus refusal %q: %d %s", blocked, w.Code, body)
		}
	}
	if windows := oldChildUnreadable(&childState{cfg: childServerConfig{Name: "a"}}, "windows", "amd64"); !strings.Contains(windows, "杀毒") || !strings.Contains(windows, "windows/amd64") {
		t.Fatalf("windows advice: %q", windows)
	}
}
