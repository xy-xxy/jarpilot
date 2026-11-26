package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

var serviceAddActions = append([]string{"service.add"}, splitServiceAdd...)

// Roles saved before "添加服务" was split keep every kind they could add.
func TestSavedServiceAddMigratesToEveryKind(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	old := `[
	  {"id":"deploy","name":"部署","base":"viewer","menu_version":2,"menus":["machines","services"],"actions":["service.add","service.control"]},
	  {"id":"control","name":"启停","base":"viewer","menu_version":2,"menus":["machines","services"],"actions":["service.control"]}
	]`
	if err := os.WriteFile(filepath.Join(paths.Base, "roles.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range serviceAddActions {
		if !accounts.roleHasAction("deploy", id) {
			t.Fatalf("migrated role lost %s", id)
		}
		if accounts.roleHasAction("control", id) {
			t.Fatalf("role without 添加服务 gained %s", id)
		}
	}
	if role, _ := accounts.rolePermissions("deploy"); role.MenuVersion != roleVersion || !accounts.roleHasAction("deploy", "service.control") {
		t.Fatalf("migrated role: %#v", role)
	}
	// Built-in roles that could add services get every kind.
	for _, base := range []string{"manager", "operator", "developer"} {
		for _, id := range serviceAddActions {
			if !accounts.roleHasAction(base, id) {
				t.Fatalf("%s lacks %s by default", base, id)
			}
		}
	}
	for _, id := range serviceAddActions {
		if accounts.roleHasAction("viewer", id) {
			t.Fatalf("viewer may %s", id)
		}
	}
}

// Each kind of service is its own permission, on its own endpoint.
func TestServiceAddKindsAreSeparatePermissions(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]string{
		"service.add": "/api/nodes/n/services", "service.add.nacos": "/api/nodes/n/nacos", "service.add.container": "/api/nodes/n/containers",
		"service.add.tomcat": "/api/nodes/n/tomcat", "service.add.existing": "/api/nodes/n/existing-service",
		"service.add.cache": "/api/nodes/n/binary-service", "service.add.storage": "/api/nodes/n/binary-service",
	}
	for _, id := range serviceAddActions {
		role := "only-" + strings.ReplaceAll(id, ".", "-")
		if err := accounts.saveRole(roleDefinition{ID: role, Name: id, Base: "viewer", Menus: []string{"machines", "services"}, Actions: []string{id}}); err != nil {
			t.Fatal(err)
		}
		for other, path := range routes {
			want := routes[id] == path
			got := roleMayMutate(accounts.effectiveRole(role, "viewer", http.MethodPost, path), http.MethodPost, path) && accounts.actionAllowed(role, http.MethodPost, path)
			if got != want {
				t.Errorf("role with %s posting %s (%s): %v, want %v", id, path, other, got, want)
			}
		}
	}

	// Redis/CDM and MinIO/RustFS share an endpoint; the requested kind decides.
	for _, u := range []struct{ name, role string }{{"cache1", "only-service-add-cache"}, {"storage1", "only-service-add-storage"}} {
		if err := accounts.create(u.name, u.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(u.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	installed := 0
	conn.writeFn = func(msg *proto.Message) error {
		if msg.Action == proto.ActionBinaryServiceInstall {
			installed++
		}
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		delete(conn.pending, msg.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"installed"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", OS: "linux", BinaryServiceInstall: true, BinaryPackages: true}, conn: conn}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	install := func(user, kind string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for key, value := range map[string]string{"name": "svc-" + kind, "kind": kind, "bind": "127.0.0.1", "port": "6380", "console_port": "6390"} {
			_ = writer.WriteField(key, value)
		}
		file, _ := writer.CreateFormFile("file", kind+"-server")
		_, _ = file.Write([]byte("program"))
		_ = writer.Close()
		r := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/binary-service", &body)
		r.SetBasicAuth(user, "test-password-123")
		r.Header.Set("Content-Type", writer.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		user, kind string
		ok         bool
	}{{"cache1", "redis", true}, {"cache1", "minio", false}, {"storage1", "rustfs", true}, {"storage1", "cdm", false}} {
		w := install(tc.user, tc.kind)
		if tc.ok && w.Code != http.StatusOK || !tc.ok && (w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "无权部署")) {
			t.Errorf("%s installing %s: %d %s", tc.user, tc.kind, w.Code, w.Body.String())
		}
	}
	if installed != 2 {
		t.Fatalf("%d installs reached the Agent, want 2", installed)
	}
	if entries, _ := os.ReadDir(paths.UploadsDir()); len(entries) != 0 {
		t.Fatalf("%d refused uploads kept", len(entries))
	}
}
