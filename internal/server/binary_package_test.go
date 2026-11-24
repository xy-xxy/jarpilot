package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestBinaryServicePackagesNeedCapableAgents(t *testing.T) {
	license := bytes.Repeat([]byte{0, 1, 2, 250}, 6<<10/4) // longer than an ordinary form field
	encoded := base64.StdEncoding.EncodeToString(license)
	for _, tc := range []struct {
		name, kind, filename, license, os string
		packages                          bool
		status                            int
		want                              string
	}{
		{"cdm", "cdm", "cdm-V1.0.x86_64.rpm", encoded, "linux", true, http.StatusOK, ""},
		{"cdm without license", "cdm", "cdm.tar.gz", "", "linux", true, http.StatusOK, ""},
		{"cdm on windows", "cdm", "cdm.rpm", "", "windows", true, http.StatusBadRequest, "只支持 Linux"},
		{"cdm on old agent", "cdm", "cdm.rpm", "", "linux", false, http.StatusBadRequest, "升级 Agent"},
		{"redis package", "redis", "redis-8.0.6-1.x86_64.rpm", "", "linux", true, http.StatusOK, ""},
		{"redis package on old agent", "redis", "Redis-x64.ZIP", "", "windows", false, http.StatusBadRequest, "升级 Agent"},
		{"redis program on old agent", "redis", "redis-server", "", "linux", false, http.StatusOK, ""},
		{"license for redis", "redis", "redis-server", encoded, "linux", true, http.StatusBadRequest, "授权文件"},
		{"license not base64", "cdm", "cdm.rpm", "***", "linux", true, http.StatusBadRequest, "授权文件"},
		{"license too large", "cdm", "cdm.rpm", base64.StdEncoding.EncodeToString(make([]byte, 33<<10)), "linux", true, http.StatusBadRequest, "授权文件"},
		{"license truncated by the field limit", "cdm", "cdm.rpm", strings.Repeat("A", 80<<10), "linux", true, http.StatusBadRequest, "授权文件"},
		{"unknown kind", "mongo", "x.rpm", "", "linux", true, http.StatusBadRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := NewPaths(t.TempDir())
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			cfg := &Config{Token: "agent-token", UIPassword: "admin-password"}
			hub := NewHub(cfg.Token, paths.NodesFile())
			conn := &agentConn{pending: map[string]chan *proto.Message{}}
			var got *proto.BinaryServiceInstallPayload
			conn.writeFn = func(msg *proto.Message) error {
				if msg.Action == proto.ActionBinaryServiceInstall {
					got = &proto.BinaryServiceInstallPayload{}
					if err := json.Unmarshal(msg.Payload, got); err != nil {
						t.Error(err)
					}
				}
				conn.pendingMu.Lock()
				ch := conn.pending[msg.ID]
				delete(conn.pending, msg.ID)
				conn.pendingMu.Unlock()
				ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"installed"}`)}
				return nil
			}
			hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", OS: tc.os, BinaryServiceInstall: true, BinaryPackages: tc.packages}, conn: conn}
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for key, value := range map[string]string{"name": "cache", "kind": tc.kind, "bind": "127.0.0.1", "port": "6380", "license": tc.license} {
				if err := writer.WriteField(key, value); err != nil {
					t.Fatal(err)
				}
			}
			file, err := writer.CreateFormFile("file", tc.filename)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = file.Write([]byte("package content"))
			_ = writer.Close()
			r := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/binary-service", &body)
			r.SetBasicAuth("admin", cfg.UIPassword)
			r.Header.Set("Content-Type", writer.FormDataContentType())
			w := httptest.NewRecorder()
			NewHandler(hub, cfg, paths, nil).ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if (tc.status == http.StatusOK) != (got != nil) {
				t.Fatalf("agent request sent = %v", got != nil)
			}
			if got != nil {
				want, _ := base64.StdEncoding.DecodeString(tc.license)
				if got.Kind != tc.kind || !bytes.Equal(got.License, want) {
					t.Fatalf("kind=%s license=%d bytes, want %d", got.Kind, len(got.License), len(want))
				}
			}
		})
	}
}

func TestStagedUploadAcceptsLicenseField(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a := &apiServer{paths: paths}
	owner := principal{Username: "alice", Role: "admin", RoleID: "admin", Hash: "hash-a"}
	for _, tc := range []struct {
		field string
		size  int
		want  int
	}{
		{"license", 40 << 10, http.StatusCreated},
		{"license", 65 << 10, http.StatusBadRequest},
		{"note", 4 << 10, http.StatusCreated},
		{"note", 5 << 10, http.StatusBadRequest},
	} {
		meta, _ := json.Marshal(map[string]any{"size": 10, "filename": "cdm.rpm", "fields": map[string]string{tc.field: strings.Repeat("A", tc.size)}})
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/n/binary-service?upload_stage=init", bytes.NewReader(meta))
		w := httptest.NewRecorder()
		a.handleStagedUpload(w, r, owner)
		if w.Code != tc.want {
			t.Fatalf("%s of %d bytes: status %d %s", tc.field, tc.size, w.Code, w.Body.String())
		}
	}
}
