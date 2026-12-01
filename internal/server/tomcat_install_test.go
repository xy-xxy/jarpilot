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

func tomcatTestHandler(t *testing.T, info proto.NodeInfo) (http.Handler, *Config, *[]*proto.Message) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{ListenAddr: "0.0.0.0:7700", Token: "test-token", UIPassword: "test-admin-password"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var sent []*proto.Message
	conn.writeFn = func(m *proto.Message) error {
		sent = append(sent, m)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		if ch != nil {
			ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"installed"}`)}
		}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{conn: conn, info: info}
	return NewHandler(hub, cfg, paths, nil), cfg, &sent
}

func tomcatUpload(t *testing.T, h http.Handler, cfg *Config, filename string, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for key, value := range fields {
		_ = mw.WriteField(key, value)
	}
	part, _ := mw.CreateFormFile("file", filename)
	_, _ = part.Write([]byte("package"))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/tomcat/install", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.SetBasicAuth("admin", cfg.UIPassword)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Deploying Tomcat from a package passes the form on to the Agent.
func TestTomcatInstallUploadForwardsItsFields(t *testing.T) {
	h, cfg, sent := tomcatTestHandler(t, proto.NodeInfo{ControlFiles: true, TomcatInstall: true})
	fields := map[string]string{"name": " shop ", "port": "9080", "java_home": " /opt/jdk17 ", "jvm_opts": "-Xmx1g", "remove_samples": "1", "auto_start": "1", "start": "1"}
	if w := tomcatUpload(t, h, cfg, "apache-tomcat-10.1.34.tar.gz", fields); w.Code != http.StatusOK {
		t.Fatalf("install: %d %s", w.Code, w.Body.String())
	}
	var got proto.TomcatInstallPayload
	for _, m := range *sent {
		if m.Action == proto.ActionTomcatInstall {
			if err := json.Unmarshal(m.Payload, &got); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got.Name != "shop" || got.Format != "tgz" || got.Port != 9080 || got.JavaHome != "/opt/jdk17" || got.JvmOpts != "-Xmx1g" || !got.RemoveSamples || !got.AutoStart || !got.Start || got.FileID == "" || got.TransferID == "" {
		t.Fatalf("payload: %+v", got)
	}
	// Each refusal names what is wrong, and only that.
	for _, tc := range []struct{ file, name, port, want, not string }{
		{"apache-tomcat-9.0.98.exe", "x", "8080", "zip 或 tar.gz", "端口"},
		{"apache-tomcat-9.0.98.zip", "x", "0", "HTTP 端口应为 1–65535", "服务名"},
		{"apache-tomcat-9.0.98.zip", " ", "8080", "请填写 Tomcat 服务名", "端口"},
	} {
		w := tomcatUpload(t, h, cfg, tc.file, map[string]string{"name": tc.name, "port": tc.port})
		if body := w.Body.String(); w.Code != http.StatusBadRequest || !strings.Contains(body, tc.want) || strings.Contains(body, tc.not) || strings.Contains(body, "MB") {
			t.Fatalf("%s %q %s: %d %s", tc.file, tc.name, tc.port, w.Code, body)
		}
	}
}

// An Agent without the feature is told to upgrade before the file is sent.
func TestTomcatInstallNeedsANewAgent(t *testing.T) {
	h, cfg, sent := tomcatTestHandler(t, proto.NodeInfo{ControlFiles: true})
	if w := tomcatUpload(t, h, cfg, "apache-tomcat-9.0.98.zip", map[string]string{"name": "x", "port": "8080"}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "升级 Agent") {
		t.Fatalf("old Agent: %d %s", w.Code, w.Body.String())
	}
	if len(*sent) != 0 {
		t.Fatalf("sent to an old Agent: %d messages", len(*sent))
	}
}

// Registering a Tomcat already on the machine marks it as Tomcat, so the
// page offers WAR uploads rather than JAR updates.
func TestRegisteredTomcatIsMarkedTomcat(t *testing.T) {
	h, cfg, sent := tomcatTestHandler(t, proto.NodeInfo{})
	body, _ := json.Marshal(map[string]any{"name": "legacy", "home": "/opt/tomcat", "port": 8080})
	r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/tomcat", bytes.NewReader(body))
	r.SetBasicAuth("admin", cfg.UIPassword)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || len(*sent) == 0 {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	var spec map[string]any
	if err := json.Unmarshal((*sent)[0].Payload, &spec); err != nil {
		t.Fatal(err)
	}
	if spec["kind"] != "tomcat" || spec["workdir"] != "/opt/tomcat" {
		t.Fatalf("spec: %+v", spec)
	}
}
