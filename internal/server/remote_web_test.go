package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"jarpilot/internal/agent"
	"jarpilot/internal/proto"
)

func TestRemoteWebLinksCreateUseExistingAndUnlink(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"developer", "viewer"} {
		if err := accounts.create(role, role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(role, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub("token", paths.NodesFile())
	sites := map[string]agent.ServiceSpec{"existing-ui": {Name: "existing-ui", JarPath: "/apps/ui.jar", WebDirs: []string{"/srv/existing/dist"}}}
	var actions []string
	makeConn := func(node string) *agentConn {
		conn := &agentConn{pending: map[string]chan *proto.Message{}}
		conn.writeFn = func(m *proto.Message) error {
			actions = append(actions, node+":"+m.Action)
			var data []byte
			var callErr error
			if node == "a" {
				if m.Action == proto.ActionGet && m.Name == "api" {
					data, _ = json.Marshal(map[string]any{"spec": agent.ServiceSpec{Name: "api", JarPath: "/apps/api.jar"}})
				} else if m.Action == proto.ActionRemove && m.Name == "api" {
					data = []byte(`{"result":"ok"}`)
				} else {
					callErr = fmt.Errorf("source action unavailable")
				}
			} else {
				switch m.Action {
				case proto.ActionAdd:
					var spec agent.ServiceSpec
					_ = json.Unmarshal(m.Payload, &spec)
					if _, exists := sites[spec.Name]; exists {
						callErr = fmt.Errorf("service exists")
					} else {
						sites[spec.Name] = spec
						data = []byte(`{"result":"created"}`)
					}
				case proto.ActionGet:
					spec, exists := sites[m.Name]
					if !exists {
						callErr = fmt.Errorf("service missing")
					} else {
						data, _ = json.Marshal(map[string]any{"spec": spec})
					}
				case proto.ActionRemove:
					delete(sites, m.Name)
					data = []byte(`{"result":"ok"}`)
				}
			}
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			response := &proto.Message{OK: callErr == nil, Data: data}
			if callErr != nil {
				response.Error = callErr.Error()
			}
			ch <- response
			return nil
		}
		return conn
	}
	hub.nodes["a"] = &nodeEntry{info: proto.NodeInfo{ID: "a", OS: "linux"}, conn: makeConn("a")}
	hub.nodes["b"] = &nodeEntry{info: proto.NodeInfo{ID: "b", OS: "linux", FrontendOnly: true}, conn: makeConn("b")}
	h := newHandler(hub, &Config{Token: "token"}, paths, nil, accounts)
	request := func(method, route, body, user string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		if user == "admin" {
			r.SetBasicAuth(user, "initial-admin-password")
		} else {
			r.SetBasicAuth(user, "test-password-123")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	base := "/api/nodes/a/services/api/remote-web"
	if w := request(http.MethodPost, base, `{"target_node":"b","path":"/srv/site/dist"}`, "viewer"); w.Code != http.StatusForbidden {
		t.Fatalf("viewer created link: %d", w.Code)
	}
	if w := request(http.MethodPost, base, `{"target_node":"a","path":"/srv/site/dist"}`, "developer"); w.Code != http.StatusBadRequest {
		t.Fatalf("same-node link accepted: %d", w.Code)
	}
	w := request(http.MethodPost, base, `{"target_node":"b","path":"/srv/site/dist"}`, "developer")
	if w.Code != http.StatusOK {
		t.Fatalf("create managed link: %d %s", w.Code, w.Body.String())
	}
	var managed remoteWebLink
	if err := json.Unmarshal(w.Body.Bytes(), &managed); err != nil || !managed.Managed || managed.TargetNode != "b" || managed.Path != "/srv/site/dist" || !sites[managed.TargetService].FrontendOnly {
		t.Fatalf("managed link or target site wrong: %+v %v", managed, err)
	}
	if w := request(http.MethodDelete, "/api/nodes/b/services/"+managed.TargetService, "", "admin"); w.Code != http.StatusConflict {
		t.Fatalf("linked target service was deletable: %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPost, base, `{"target_node":"b","path":"/srv/site/dist"}`, "developer"); w.Code != http.StatusOK {
		t.Fatalf("retry managed link failed: %d", w.Code)
	}
	w = request(http.MethodPost, base, `{"target_node":"b","target_service":"existing-ui","scope":"web:0"}`, "developer")
	if w.Code != http.StatusOK {
		t.Fatalf("link existing site: %d %s", w.Code, w.Body.String())
	}
	var existing remoteWebLink
	if err := json.Unmarshal(w.Body.Bytes(), &existing); err != nil || existing.Managed || existing.Path != "/srv/existing/dist" {
		t.Fatalf("existing site link wrong: %+v %v", existing, err)
	}
	h = newHandler(hub, &Config{Token: "token"}, paths, nil, accounts)
	w = request(http.MethodGet, base, "", "developer")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), managed.ID) || !strings.Contains(w.Body.String(), existing.ID) {
		t.Fatalf("links were not persisted: %d %s", w.Code, w.Body.String())
	}
	if info, err := os.Stat(paths.RemoteWebLinks()); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("link file permissions: %v %v", info, err)
	}
	if w := request(http.MethodDelete, base+"/"+managed.ID, "", "developer"); w.Code != http.StatusOK {
		t.Fatalf("unlink managed site: %d %s", w.Code, w.Body.String())
	}
	if _, exists := sites[managed.TargetService]; exists {
		t.Fatal("managed site definition was left on target Agent")
	}
	if w := request(http.MethodDelete, base+"/"+existing.ID, "", "developer"); w.Code != http.StatusOK {
		t.Fatalf("unlink existing site: %d %s", w.Code, w.Body.String())
	}
	if _, exists := sites["existing-ui"]; !exists {
		t.Fatal("existing target service was removed with its link")
	}
	w = request(http.MethodPost, base, `{"target_node":"b","path":"/srv/site/dist"}`, "developer")
	if w.Code != http.StatusOK {
		t.Fatalf("recreate link before source deletion: %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodDelete, "/api/nodes/a/services/api", "", "admin"); w.Code != http.StatusOK {
		t.Fatalf("delete source service: %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodGet, base, "", "developer"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"links":[]`) {
		t.Fatalf("source deletion left stale associations: %d %s", w.Code, w.Body.String())
	}
	if len(sites) != 1 {
		t.Fatalf("source deletion left managed target definitions: %+v", sites)
	}
	if len(actions) == 0 {
		t.Fatal("no Agent actions recorded")
	}
}
