package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"jarpilot/internal/proto"
)

// Installing a proxy from a package passes the install directory, the kind
// and the confirmation to overwrite on to the Agent.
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
	upload := func(fields map[string]string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for _, key := range []string{"dest", "path", "proxy_type", "extract", "overwrite"} {
			if value, ok := fields[key]; ok {
				_ = mw.WriteField(key, value)
			}
		}
		part, _ := mw.CreateFormFile("file", "nginx-1.26.2.zip")
		_, _ = part.Write([]byte("zip"))
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/nginx/upload", &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.SetBasicAuth("admin", cfg.UIPassword)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := upload(map[string]string{"dest": "install", "path": ` D:\nginx `, "proxy_type": "nginx", "extract": "1", "overwrite": "1"}); w.Code != http.StatusOK {
		t.Fatalf("install: %d %s", w.Code, w.Body.String())
	}
	if len(got) != 1 || got[0].Dest != "install" || got[0].Path != `D:\nginx` || got[0].ProxyType != "nginx" || !got[0].Extract || !got[0].Overwrite || got[0].StripTop {
		t.Fatalf("payload: %+v", got)
	}
	if w := upload(map[string]string{"dest": "install", "proxy_type": "crest"}); w.Code != http.StatusBadRequest || len(got) != 1 {
		t.Fatalf("install without a directory: %d %s", w.Code, w.Body.String())
	}
	// An ordinary upload is unchanged: no install fields.
	if w := upload(map[string]string{"dest": "bin", "path": "nginx.exe", "proxy_type": "crest", "overwrite": "1"}); w.Code != http.StatusOK {
		t.Fatalf("bin upload: %d %s", w.Code, w.Body.String())
	}
	if p := got[len(got)-1]; p.Dest != "bin" || p.Path != "nginx.exe" || p.ProxyType != "" || p.Overwrite {
		t.Fatalf("bin upload payload: %+v", p)
	}
}
