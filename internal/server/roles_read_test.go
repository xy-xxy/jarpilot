package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

// A role given an operation beyond its base reads that feature too: the page
// loads what it shows before anything is changed. A role without the
// operation is still turned away.
func TestReadsFollowOperationsGrantedBeyondTheBase(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	all := []string{"dashboard", "machines", "monitoring", "services", "files", "releases", "logs"}
	for id, actions := range map[string][]string{
		"granted": {"machine.terminal", "machine.env", "machine.time", "service.file"},
		"plain":   nil,
	} {
		if err := accounts.saveRole(roleDefinition{ID: id, Name: id, Base: "viewer", Menus: all, Actions: actions}); err != nil {
			t.Fatal(err)
		}
		if err := accounts.create("u-"+id, id, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess("u-"+id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := accounts.create("viewer1", "viewer", "test-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("viewer1", true, nil); err != nil {
		t.Fatal(err)
	}
	// A manager-based custom role whose machine.terminal action was unchecked
	// must also be turned away from disk and system-package endpoints (even GET).
	if err := accounts.saveRole(roleDefinition{ID: "mgr-noterm", Name: "mgr-noterm", Base: "manager", Menus: all, Actions: []string{"machine.env", "machine.time", "service.file"}}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("u-noterm", "mgr-noterm", "test-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("u-noterm", true, nil); err != nil {
		t.Fatal(err)
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(m *proto.Message) error {
		data := `{}`
		switch m.Action {
		case proto.ActionDiskList:
			data = `{"supported":true,"volumes":[]}`
		case proto.ActionSystemPkgInfo:
			data = `{"supported":true,"os":"linux","arch":"amd64"}`
		case proto.ActionMachineEnvGet:
			data = `{"values":{},"revision":"r"}`
		case proto.ActionReadFileChunk:
			data = `{"data":"","eof":true}`
		}
		go func() {
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- &proto.Message{OK: true, Data: json.RawMessage(data)}
			}
		}()
		return nil
	}
	hub.nodes["n"] = &nodeEntry{conn: conn, info: proto.NodeInfo{ID: "n", OS: "linux", DiskMount: true, SystemPackages: true, MachineEnv: true, SystemTime: true, FileDownload: true, ControlFiles: true}}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	get := func(user, path string) int {
		return basicRequest(t, h, http.MethodGet, path, user, "test-password-123", nil).Code
	}
	for _, path := range []string{"/api/nodes/n/disks", "/api/nodes/n/system-packages", "/api/nodes/n/machine-env", "/api/nodes/n/system-time"} {
		if code := get("u-granted", path); code == http.StatusForbidden {
			t.Errorf("granted role refused %s", path)
		}
		for _, user := range []string{"u-plain", "viewer1"} {
			if code := get(user, path); code != http.StatusForbidden {
				t.Errorf("%s read %s: %d", user, path, code)
			}
		}
	}
	for _, path := range []string{"/api/nodes/n/disks", "/api/nodes/n/system-packages"} {
		if code := get("u-noterm", path); code != http.StatusForbidden {
			t.Errorf("mgr-noterm read %s: %d, want 403", path, code)
		}
	}
	for _, path := range []string{"/api/nodes/n/disks/dirs", "/api/nodes/n/disks/mount"} {
		if code := basicRequest(t, h, http.MethodPost, path, "u-noterm", "test-password-123", []byte(`{}`)).Code; code != http.StatusForbidden {
			t.Errorf("mgr-noterm post %s: %d, want 403", path, code)
		}
	}
	if code := get("u-noterm", "/api/nodes/n/machine-env"); code == http.StatusForbidden {
		t.Errorf("mgr-noterm refused /api/nodes/n/machine-env: %d", code)
	}
	api := &apiServer{accounts: accounts}
	req := httptest.NewRequest(http.MethodGet, "/api/nodes/c~n/disks", nil)
	req = req.WithContext(context.WithValue(req.Context(), principalContextKey{}, principal{Username: "u-noterm", Role: "manager", RoleID: "mgr-noterm"}))
	if code, _ := api.childAccessError(req.Context(), req, nil, "c~n", "n", []string{"disks"}, nil); code != http.StatusForbidden {
		t.Errorf("childAccessError mgr-noterm /disks = %d, want 403", code)
	}
	reqGranted := httptest.NewRequest(http.MethodGet, "/api/nodes/c~n/disks", nil)
	reqGranted = reqGranted.WithContext(context.WithValue(reqGranted.Context(), principalContextKey{}, principal{Username: "u-granted", Role: "viewer", RoleID: "granted"}))
	if code, err := api.childAccessError(reqGranted.Context(), reqGranted, nil, "c~n", "n", []string{"disks"}, nil); code != 0 || err != nil {
		t.Errorf("childAccessError granted /disks = %d %v, want 0 nil", code, err)
	}
}
