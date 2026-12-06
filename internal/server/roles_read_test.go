package server

import (
	"encoding/json"
	"net/http"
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
}
