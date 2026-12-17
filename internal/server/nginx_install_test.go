package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// Installing a proxy from a package passes the install directory, the kind
// the confirmation to overwrite and the automatic restart on to the Agent.
func TestNginxInstallUploadForwardsItsFields(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{ListenAddr: "0.0.0.0:7700", Token: "test-token", UIPassword: "test-admin-password"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var got []proto.PutFilePayload
	conn.writeFn = func(m *proto.Message) error {
		if m.Action == proto.ActionNginxPutFile {
			var p proto.PutFilePayload
			if err := json.Unmarshal(m.Payload, &p); err != nil {
				t.Fatal(err)
			}
			got = append(got, p)
		}
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"installed"}`)}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{conn: conn, info: proto.NodeInfo{ControlFiles: true, NginxInstall: true}}
	h := NewHandler(hub, cfg, paths, nil)
	// One login for all uploads: each password check takes long with -race.
	var session *http.Cookie
	csrf := ""
	send := func(r *http.Request) *httptest.ResponseRecorder {
		r.Header.Set("Origin", "http://example.com")
		r.Header.Set("X-JarPilot-CSRF", csrf)
		if session != nil {
			r.AddCookie(session)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	login := send(httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"admin","password":"test-admin-password"}`)))
	if login.Code != http.StatusOK || len(login.Result().Cookies()) != 1 {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	session = login.Result().Cookies()[0]
	var me struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(send(httptest.NewRequest(http.MethodGet, "/api/me", nil)).Body.Bytes(), &me); err != nil || me.CSRF == "" {
		t.Fatalf("session: %+v %v", me, err)
	}
	csrf = me.CSRF
	upload := func(fields map[string]string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for _, key := range []string{"dest", "path", "proxy_type", "extract", "overwrite", "auto_restart"} {
			if value, ok := fields[key]; ok {
				_ = mw.WriteField(key, value)
			}
		}
		part, _ := mw.CreateFormFile("file", "nginx-1.26.2.zip")
		_, _ = part.Write([]byte("zip"))
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/nginx/upload", &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		return send(r)
	}
	if w := upload(map[string]string{"dest": "install", "path": ` D:\nginx `, "proxy_type": "nginx", "extract": "1", "overwrite": "1", "auto_restart": "1"}); w.Code != http.StatusOK {
		t.Fatalf("install: %d %s", w.Code, w.Body.String())
	}
	if len(got) != 1 || got[0].Dest != "install" || got[0].Path != `D:\nginx` || got[0].ProxyType != "nginx" || !got[0].Extract || !got[0].Overwrite || !got[0].AutoRestart || got[0].StripTop {
		t.Fatalf("payload: %+v", got)
	}
	if w := upload(map[string]string{"dest": "install", "proxy_type": "crest"}); w.Code != http.StatusBadRequest || len(got) != 1 {
		t.Fatalf("install without a directory: %d %s", w.Code, w.Body.String())
	}
	// Not asked for: off.
	if w := upload(map[string]string{"dest": "install", "path": "/opt/crest", "proxy_type": "crest"}); w.Code != http.StatusOK || len(got) != 2 || got[1].AutoRestart {
		t.Fatalf("install without the automatic restart: %d %s %+v", w.Code, w.Body.String(), got)
	}
	// An ordinary upload is unchanged: no install fields.
	if w := upload(map[string]string{"dest": "bin", "path": "nginx.exe", "proxy_type": "crest", "overwrite": "1", "auto_restart": "1"}); w.Code != http.StatusOK {
		t.Fatalf("bin upload: %d %s", w.Code, w.Body.String())
	}
	if p := got[len(got)-1]; p.Dest != "bin" || p.Path != "nginx.exe" || p.ProxyType != "" || p.Overwrite || p.AutoRestart {
		t.Fatalf("bin upload payload: %+v", p)
	}
}

// The page offers the automatic restart only for Agents that report it.
func TestNodesReportProxyAutoRestart(t *testing.T) {
	hub := NewHub("test-token", NewPaths(t.TempDir()).NodesFile())
	hub.nodes["new"] = &nodeEntry{info: proto.NodeInfo{ID: "new", Name: "a", ProxyAutoRestart: true}}
	hub.nodes["old"] = &nodeEntry{info: proto.NodeInfo{ID: "old", Name: "b"}}
	data, err := json.Marshal(hub.Nodes())
	if err != nil {
		t.Fatal(err)
	}
	var nodes []map[string]any
	if err := json.Unmarshal(data, &nodes); err != nil || len(nodes) != 2 {
		t.Fatalf("nodes: %s %v", data, err)
	}
	if nodes[0]["proxy_auto_restart"] != true || nodes[1]["proxy_auto_restart"] != nil {
		t.Fatalf("proxy_auto_restart: %v and %v", nodes[0]["proxy_auto_restart"], nodes[1]["proxy_auto_restart"])
	}
}
