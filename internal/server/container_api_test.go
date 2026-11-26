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

func TestContainerAPI(t *testing.T) {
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
		{ID: "deployer", Name: "部署", Base: "viewer", Menus: []string{"machines", "services"}, Actions: []string{"service.add.container"}},
		{ID: "jaronly", Name: "只加 JAR", Base: "viewer", Menus: []string{"machines", "services"}, Actions: []string{"service.add"}},
		{ID: "updater", Name: "更新", Base: "viewer", Menus: []string{"machines", "services"}, Actions: []string{"service.jar"}},
		{ID: "neither", Name: "无权", Base: "manager", Menus: []string{"machines", "services"}, Actions: []string{"service.control"}},
	} {
		if err := accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []struct{ name, role string }{{"operator1", "operator"}, {"developer1", "developer"}, {"deployer1", "deployer"}, {"jaronly1", "jaronly"}, {"updater1", "updater"}, {"neither1", "neither"}} {
		if err := accounts.create(u.name, u.role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(u.name, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var last *proto.Message
	conn.writeFn = func(msg *proto.Message) error {
		if msg.Action == proto.ActionList {
			conn.pendingMu.Lock()
			ch := conn.pending[msg.ID]
			conn.pendingMu.Unlock()
			ch <- &proto.Message{OK: true, Data: json.RawMessage(`[]`)}
			return nil
		}
		last = msg
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", Containers: true, StartDependencies: true, ControlFiles: true}, conn: conn}
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	send := func(username, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		password := "test-password-123"
		if username == "viewer" {
			password = "viewer-password-123"
		}
		r.SetBasicAuth(username, password)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	deploy := `{"source":{"type":"pull","username":"u","password":"p"},"fields":{"start":true,"replace":true,"spec":{"name":"shop","container":{"image":"web:1","ports":["8080:80"]},"env":{"A":"1"}}}}`
	update := `{"source":{"type":"local"},"fields":{"image":"web:2"}}`
	const info, containers, change = "/api/nodes/n/containers", "/api/nodes/n/containers", "/api/nodes/n/services/shop/container"
	for user, want := range map[string][3]bool{ // read, deploy, update
		"operator1": {true, true, true}, "developer1": {true, true, true}, "deployer1": {true, true, false}, "jaronly1": {}, "updater1": {true, false, true}, "neither1": {}, "viewer": {},
	} {
		for i, r := range [][3]string{{http.MethodGet, info, ""}, {http.MethodPost, containers, deploy}, {http.MethodPost, change, update}} {
			got := send(user, r[0], r[1], "application/json", []byte(r[2]))
			if allowed := got.Code == http.StatusOK; allowed != want[i] || !allowed && got.Code != http.StatusForbidden {
				t.Errorf("%s %s %s: %d %s", user, r[0], r[1], got.Code, got.Body)
			}
		}
	}
	if got := send("operator1", http.MethodPost, containers, "application/json", []byte(deploy)); got.Code != http.StatusOK {
		t.Fatalf("deploy: %d %s", got.Code, got.Body)
	}
	var p proto.ContainerDeployPayload
	if err := json.Unmarshal(last.Payload, &p); err != nil || last.Action != proto.ActionContainerDeploy || p.Type != "pull" || p.Username != "u" || p.Password != "p" || !p.Start || !p.Replace ||
		p.Spec.Name != "shop" || p.Spec.Kind != "container" || p.Spec.Container.Image != "web:1" || p.Spec.Env["A"] != "1" {
		t.Fatalf("payload: %s %v", last.Payload, err)
	}
	if got := send("operator1", http.MethodPost, change, "application/json", []byte(`{"source":{"type":"history"},"fields":{"history_id":"sha256:`+strings.Repeat("a", 64)+`"}}`)); got.Code != http.StatusOK || last.Name != "shop" {
		t.Fatalf("history: %d %s", got.Code, got.Body)
	}
	before := last
	for _, r := range [][2]string{
		{containers, ``}, {containers, `[]`}, {containers, `{"source":{"type":"upload","file_id":"x"},"fields":{"spec":{"name":"shop","container":{"image":"a"}}}}`},
		{containers, `{"source":{"type":"local"},"fields":{"spec":{"name":"shop"}}}`}, {containers, `{"source":{"type":"local"},"fields":{"spec":{"name":"../x","container":{"image":"a"}}}}`},
		{containers, `{"source":{"type":"local"},"fields":{"spec":7}}`}, {containers, `{"fields":{"spec":{"name":"` + strings.Repeat("x", maxContainerSpec) + `"}}}`},
		{change, `{"source":{"type":"history"},"fields":{}}`}, {change, `{"source":{"type":"local"},"fields":{"image":"a","history_id":"sha256:x"}}`}, {change, `{"source":{"type":"history"},"fields":{"history_id":"--rm"}}`},
	} {
		if got := send("operator1", http.MethodPost, r[0], "application/json", []byte(r[1])); got.Code != http.StatusBadRequest && got.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s %.60s: %d %s", r[0], r[1], got.Code, got.Body)
		}
	}
	if last != before {
		t.Fatal("an invalid request reached the Agent")
	}
	// With an archive, which is not kept afterwards.
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("request", `{"fields":{"start":false,"spec":{"name":"up","container":{"image":""}}}}`)
	file, _ := form.CreateFormFile("file", "image.tar")
	_, _ = file.Write([]byte("archive"))
	_ = form.Close()
	if got := send("developer1", http.MethodPost, containers, form.FormDataContentType(), body.Bytes()); got.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", got.Code, got.Body)
	}
	p = proto.ContainerDeployPayload{}
	if err := json.Unmarshal(last.Payload, &p); err != nil || p.Type != "upload" || p.Size != 7 || p.FileID == "" || p.SHA256 == "" || p.Spec.Name != "up" {
		t.Fatalf("upload payload: %s %v", last.Payload, err)
	}
	if left, _ := os.ReadDir(paths.UploadsDir()); len(left) != 0 {
		t.Errorf("archive kept: %v", left)
	}
	hub.nodes["n"].info.Containers = false
	for _, r := range [][3]string{{http.MethodGet, info, ""}, {http.MethodPost, containers, deploy}, {http.MethodPost, change, update}} {
		if got := send("operator1", r[0], r[1], "application/json", []byte(r[2])); got.Code != http.StatusConflict {
			t.Errorf("old Agent %s %s: %d", r[0], r[1], got.Code)
		}
	}
}

// A command somebody watches must not keep its Agent from being upgraded.
func TestLongPollsAreNotMutations(t *testing.T) {
	for action, want := range map[string]bool{
		proto.ActionTerminalRead: false, proto.ActionTerminalStop: false, proto.ActionContainerInfo: false, proto.ActionRelayRead: false,
		proto.ActionTerminalStart: true, proto.ActionTerminalExec: true, proto.ActionContainerDeploy: true, proto.ActionContainerUpdate: true,
	} {
		if got := trackedNodeMutation(action); got != want {
			t.Errorf("%s: %v", action, got)
		}
	}
}
