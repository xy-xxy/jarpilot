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

func TestFileDownloadBase(t *testing.T) {
	for _, tt := range []struct {
		name, public, want string
		invalid            bool
	}{
		{name: "reverse uses agent config"},
		{name: "ipv6 TLS", public: "https://[2001:db8::1]:7700", want: "https://[2001:db8::1]:7700"},
		{name: "explicit proxy", public: "https://console.example/pilot/", want: "https://console.example/pilot"},
		{name: "explicit reverse", public: "https://console.example", want: "https://console.example"},
		{name: "invalid public", public: "http:///", invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &apiServer{cfg: &Config{PublicURL: tt.public}}
			got, err := a.fileDownloadBase()
			if (err != nil) != tt.invalid || got != tt.want {
				t.Fatalf("got %q, %v; want %q, invalid=%v", got, err, tt.want, tt.invalid)
			}
		})
	}
}

func TestAllUploadRoutesUseControlTransfer(t *testing.T) {
	for _, tt := range []struct{ path, action string }{
		{"/api/agents/upgrade", proto.ActionAgentUpdate},
		{"/api/nodes/n/agent", proto.ActionAgentUpdate},
		{"/api/nodes/n/jdks", proto.ActionJdkInstall},
		{"/api/nodes/n/nacos", proto.ActionNacosInstall},
		{"/api/nodes/n/binary-service", proto.ActionBinaryServiceInstall},
		{"/api/nodes/n/nginx/upload", proto.ActionNginxPutFile},
		{"/api/nodes/n/services/app/jar", proto.ActionUpdateJar},
		{"/api/nodes/n/services/app/file", proto.ActionPutFile},
	} {
		t.Run(tt.path, func(t *testing.T) {
			paths := NewPaths(t.TempDir())
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			cfg := &Config{ListenAddr: "0.0.0.0:7700", Token: "test-token", UIPassword: "test-admin-password"}
			h := NewHub(cfg.Token, paths.NodesFile())
			ac := &agentConn{localHost: "192.168.5.10", pending: map[string]chan *proto.Message{}}
			var received []proto.Message
			ac.writeFn = func(m *proto.Message) error {
				received = append(received, *m)
				if m.Action != proto.ActionList {
					var p proto.PutFilePayload
					if err := json.Unmarshal(m.Payload, &p); err != nil {
						t.Fatal(err)
					}
					ac.fileMu.Lock()
					grant := ac.files[p.TransferID]
					limit := int64(0)
					if grant != nil {
						limit = grant.chunkLimit
					}
					ac.fileMu.Unlock()
					if m.Action == proto.ActionAgentUpdate && limit != proto.AgentUpgradeChunkSize {
						t.Fatalf("agent upgrade did not use small chunks: %d", limit)
					}
					payload, _ := json.Marshal(proto.FileChunkRequest{TransferID: p.TransferID, FileID: p.FileID})
					response := ac.fileResponse(&proto.Message{Payload: payload})
					if !response.OK {
						t.Fatalf("file grant missing during operation: %s", response.Error)
					}
					var chunk proto.FileChunk
					if err := json.Unmarshal(response.Data, &chunk); err != nil {
						t.Fatal(err)
					}
					if string(chunk.Data) != "file contents" || !chunk.EOF {
						t.Fatalf("bad chunk: %+v", chunk)
					}
				}
				ac.pendingMu.Lock()
				ch := ac.pending[m.ID]
				delete(ac.pending, m.ID)
				ac.pendingMu.Unlock()
				ch <- &proto.Message{OK: true, Data: json.RawMessage(`{}`)}
				return nil
			}
			h.nodes["n"] = &nodeEntry{conn: ac, info: proto.NodeInfo{ControlFiles: true, PreserveUpgrade: true, SafeDeploy: true, NacosInstall: true, BinaryServiceInstall: true}}
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			for k, v := range map[string]string{"name": "jdk-test", "path": "app.conf", "targets": "n", "major": "2", "port": "8848", "memory_mb": "512", "kind": "redis", "bind": "127.0.0.1", "auth_configured": "1", "auth_enabled": "1", "token_secret": "example-base64", "identity_key": "key", "identity_value": "value"} {
				if err := mw.WriteField(k, v); err != nil {
					t.Fatal(err)
				}
			}
			part, err := mw.CreateFormFile("file", "test.zip")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte("file contents")); err != nil {
				t.Fatal(err)
			}
			if err := mw.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "http://untrusted-host.example"+tt.path, &body)
			r.Header.Set("Content-Type", mw.FormDataContentType())
			r.SetBasicAuth("admin", cfg.UIPassword)
			r.Header.Set("X-Forwarded-Host", "another-untrusted.example")
			w := httptest.NewRecorder()
			NewHandler(h, cfg, paths, nil).ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
			}
			if len(received) == 0 || received[0].Action != tt.action {
				t.Fatalf("unexpected messages: %+v", received)
			}
			var p proto.PutFilePayload
			if err := json.Unmarshal(received[0].Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.DownloadBaseURL != "" || p.TransferID == "" || p.FileID == "" || p.SHA256 == "" || p.Size != 13 {
				t.Fatalf("incomplete download metadata: %+v", p)
			}
			if tt.action == proto.ActionNacosInstall {
				var nacos proto.NacosInstallPayload
				if err := json.Unmarshal(received[0].Payload, &nacos); err != nil || !nacos.AuthConfigured || !nacos.AuthEnabled || nacos.TokenSecret != "example-base64" || nacos.IdentityKey != "key" || nacos.IdentityValue != "value" {
					t.Fatalf("Nacos auth settings were not forwarded: %+v %v", nacos, err)
				}
			}
			if len(ac.files) != 0 {
				t.Fatal("grant retained after operation")
			}
		})
	}
}
