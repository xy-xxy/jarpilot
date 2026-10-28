package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func testHandler(t *testing.T, cfg *Config) http.Handler {
	t.Helper()
	dir := t.TempDir()
	paths := NewPaths(dir)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("tok", paths.NodesFile(), cfg.AllowedOrigins)
	return NewHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(dir, "dial.json"), nil))
}

func req(h http.Handler, method, path, user, pass string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	if pass != "" {
		r.SetBasicAuth(user, pass)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAuthRoles(t *testing.T) {
	h := testHandler(t, &Config{ListenAddr: "x", Token: "tok", UIPassword: "adm", ViewerPassword: "view"})

	if got := req(h, "GET", "/api/nodes", "", "").Code; got != 401 {
		t.Errorf("无认证 GET = %d, want 401", got)
	}
	if got := req(h, "GET", "/api/nodes", "u", "view").Code; got != 200 {
		t.Errorf("只读 GET = %d, want 200", got)
	}
	if got := req(h, "POST", "/api/nodes/x/label", "u", "view").Code; got != 403 {
		t.Errorf("只读 POST = %d, want 403", got)
	}
	if got := req(h, "POST", "/api/nodes/x/label", "u", "adm").Code; got == 401 || got == 403 {
		t.Errorf("管理 POST 不应被拒: %d", got)
	}
	if got := req(h, "GET", "/api/audit", "u", "view").Code; got != 403 {
		t.Errorf("只读查审计 = %d, want 403", got)
	}
	if got := req(h, "GET", "/api/audit", "u", "adm").Code; got != 200 {
		t.Errorf("管理查审计 = %d, want 200", got)
	}
	if got := req(h, "GET", "/api/nodes", "u", "wrong").Code; got != 401 {
		t.Errorf("错误密码 = %d, want 401", got)
	}
}

func TestAuthFailsClosedWhenNoPasswords(t *testing.T) {
	h := testHandler(t, &Config{ListenAddr: "x", Token: "tok"})
	if got := req(h, "GET", "/api/nodes", "", "").Code; got != 401 {
		t.Errorf("无密码配置必须拒绝访问，GET = %d, want 401", got)
	}
}

func TestAuthRateLimitAfterRepeatedFailures(t *testing.T) {
	h := testHandler(t, &Config{ListenAddr: "x", Token: "tok", UIPassword: "secure-password"})
	for i := 0; i < authFailureLimit; i++ {
		if got := req(h, "GET", "/api/nodes", "u", "wrong").Code; got != http.StatusUnauthorized {
			t.Fatalf("attempt %d status=%d, want 401", i+1, got)
		}
	}
	if got := req(h, "GET", "/api/nodes", "u", "secure-password").Code; got != http.StatusTooManyRequests {
		t.Fatalf("locked address status=%d, want 429", got)
	}
}

func TestAuditorLogAndRead(t *testing.T) {
	a := NewAuditor(filepath.Join(t.TempDir(), "audit.log"))
	for _, p := range []string{"/api/a", "/api/b", "/api/c"} {
		r := httptest.NewRequest("POST", p, nil)
		r.RemoteAddr = "10.0.0.5:1234"
		a.Log("admin", r, 200)
	}
	got := a.ReadLast(2)
	if len(got) != 2 {
		t.Fatalf("ReadLast(2) len = %d", len(got))
	}
	if got[0].Path != "/api/c" || got[1].Path != "/api/b" {
		t.Errorf("应最新在前: %+v", got)
	}
	if got[0].IP != "10.0.0.5" {
		t.Errorf("IP 解析错误: %q", got[0].IP)
	}
}

func TestMutatingRequestsAudited(t *testing.T) {
	dir := t.TempDir()
	paths := NewPaths(dir)
	_ = paths.EnsureDirs()
	hub := NewHub("tok", paths.NodesFile())
	cfg := &Config{ListenAddr: "x", Token: "tok", UIPassword: "admin"}
	h := NewHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(dir, "dial.json"), nil))

	req(h, "POST", "/api/nodes/zz/label", "u", "admin")
	req(h, "GET", "/api/nodes", "u", "admin")

	aud := NewAuditor(paths.AuditLog())
	entries := aud.ReadLast(10)
	if len(entries) != 1 {
		t.Fatalf("审计条数 = %d, want 1（GET 不记）", len(entries))
	}
	if entries[0].Method != "POST" || entries[0].Path != "/api/nodes/zz/label" {
		t.Errorf("审计内容错误: %+v", entries[0])
	}
}

func TestNodesPersistence(t *testing.T) {
	f := filepath.Join(t.TempDir(), "nodes.json")
	h := NewHub("tok", f)
	h.mu.Lock()
	h.nodes["n1"] = &nodeEntry{label: "机器一"}
	h.nodes["n1"].info.ID = "n1"
	h.nodes["n1"].info.Name = "host1"
	h.saveStateLocked()
	h.mu.Unlock()

	h2 := NewHub("tok", f)
	views := h2.Nodes()
	if len(views) != 1 || views[0].Name != "host1" || views[0].Label != "机器一" || views[0].Online {
		t.Errorf("持久化恢复错误: %+v", views)
	}
	if err := h2.RemoveNode("n1"); err != nil {
		t.Fatal(err)
	}
	if len(NewHub("tok", f).Nodes()) != 0 {
		t.Error("移除后仍被持久化")
	}
}
