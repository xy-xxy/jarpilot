package agent

import (
	"crypto/md5"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestNacosManageAuthenticatedNamespaceAndConfigCRUD(t *testing.T) {
	for _, major := range []int{2, 3} {
		t.Run(strconv.Itoa(major), func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				if strings.HasSuffix(r.URL.Path, "/auth/login") || strings.HasSuffix(r.URL.Path, "/auth/user/login") {
					if err := r.ParseForm(); err != nil || r.Form.Get("username") != "nacos" || r.Form.Get("password") != "secret" {
						t.Errorf("login credentials lost: %v", err)
					}
					_, _ = w.Write([]byte(`{"accessToken":"test-token"}`))
					return
				}
				if strings.HasSuffix(r.URL.Path, "/auth/user/admin") || strings.HasSuffix(r.URL.Path, "/auth/users/admin") {
					user := `{"username":"nacos","password":"chosen-password-123"}`
					if major == 3 {
						user = `{"code":0,"message":"success","data":` + user + `}`
					}
					_, _ = w.Write([]byte(user))
					return
				}
				if major == 3 {
					if r.Header.Get("Authorization") != "Bearer test-token" || r.URL.Query().Get("accessToken") != "" {
						t.Error("Nacos 3 token was not in Authorization header")
					}
				} else if r.URL.Query().Get("accessToken") != "test-token" {
					t.Error("Nacos 2 accessToken missing")
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/namespace/list"):
					_, _ = w.Write([]byte(`{"code":0,"data":[{"namespace":"test","namespaceShowName":"Testing","namespaceDesc":"demo","configCount":1}]}`))
				case strings.HasSuffix(r.URL.Path, "/cs/config/list") || r.URL.Path == "/nacos/v1/cs/configs":
					body := `{"totalCount":1,"pageNumber":1,"pageItems":[{"dataId":"app.yml","groupName":"DEFAULT_GROUP","type":"yaml"}]}`
					if major == 3 {
						body = `{"code":0,"data":` + body + `}`
					}
					_, _ = w.Write([]byte(body))
				case strings.HasSuffix(r.URL.Path, "/cs/config") && r.Method == http.MethodGet:
					if major == 3 {
						_, _ = w.Write([]byte(`{"code":0,"data":{"content":"a: 1","type":"yaml"}}`))
					} else {
						_, _ = w.Write([]byte(`{"code":0,"data":"a: 1"}`))
					}
				default:
					_, _ = w.Write([]byte(`{"code":0,"data":true}`))
				}
			}))
			defer server.Close()
			_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			portNumber, _ := strconv.Atoi(port)
			paths := NewPaths(t.TempDir())
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			cfg := &AgentConfig{}
			mgr := NewManager(cfg, paths)
			spec := &ServiceSpec{Name: "nacos", Kind: "nacos", NacosMajor: major, JarPath: filepath.Join(paths.Base, "nacos-server.jar"), HealthCheck: &HealthCheck{Type: "tcp", Target: port}}
			if err := mgr.Add(spec); err != nil {
				t.Fatal(err)
			}
			connector, err := NewConnector(cfg, mgr, paths)
			if err != nil {
				t.Fatal(err)
			}
			base := proto.NacosManagePayload{Major: major, Port: portNumber, Username: "nacos", Password: "secret", NamespaceID: "test", Group: "DEFAULT_GROUP", DataID: "app.yml"}
			digest := md5.Sum([]byte("a: 1"))
			md5Text := hex.EncodeToString(digest[:])
			for _, op := range []string{"namespaces", "configs", "config_get", "namespace_create", "namespace_update", "namespace_delete", "config_publish", "config_delete"} {
				p := base
				p.Op = op
				p.NamespaceName = "Testing"
				p.Content = "a: 2"
				p.ConfigType = "yaml"
				if op == "config_publish" || op == "config_delete" {
					p.ExpectedMD5 = md5Text
				}
				result, err := connector.NacosManage("nacos", p)
				if err != nil {
					t.Fatalf("%s: %v", op, err)
				}
				switch op {
				case "namespaces":
					if result["namespaces"].([]map[string]any)[0]["id"] != "test" {
						t.Fatal(result)
					}
				case "configs":
					if result["total"] != 1 || result["configs"].([]map[string]any)[0]["data_id"] != "app.yml" {
						t.Fatal(result)
					}
				case "config_get":
					if result["content"] != "a: 1" {
						t.Fatal(result)
					}
				default:
					if result["result"] != "ok" {
						t.Fatal(result)
					}
				}
			}
			if len(calls) != 18 {
				t.Fatalf("expected login + API for each operation, got %v", calls)
			}
			initialized, err := connector.NacosManage("nacos", proto.NacosManagePayload{Op: "admin_init", Major: major, Port: portNumber, NewPassword: "chosen-password-123"})
			if err != nil || initialized["username"] != "nacos" {
				t.Fatalf("admin init failed: %+v %v", initialized, err)
			}
			if _, err := connector.NacosManage("nacos", proto.NacosManagePayload{Op: "admin_init", Major: major, Port: portNumber, NewPassword: "short"}); err == nil {
				t.Fatal("weak admin password accepted")
			}
			stale := base
			stale.Op = "config_publish"
			stale.Content = "new"
			stale.ExpectedMD5 = strings.Repeat("0", 32)
			if _, err := connector.NacosManage("nacos", stale); err == nil {
				t.Fatal("stale config edit was published")
			}
			if _, err := connector.NacosManage("nacos", proto.NacosManagePayload{Op: "namespace_delete", Major: major, Port: portNumber, Username: "nacos", Password: "secret", NamespaceID: "public"}); err == nil {
				t.Fatal("default namespace deleted")
			}
			if _, err := connector.NacosManage("nacos", proto.NacosManagePayload{Op: "config_publish", Major: major, Port: portNumber, Username: "nacos", Password: "secret", NamespaceID: "test", Group: "DEFAULT_GROUP", DataID: "app.yml", Content: strings.Repeat("x", (1<<20)+1)}); err == nil {
				t.Fatal("oversized config accepted")
			}
		})
	}
}
