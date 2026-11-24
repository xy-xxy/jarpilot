package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// replyingHub serves one node whose Agent answers every request with OK and
// records the payload sent for action.
func replyingHub(t *testing.T, info proto.NodeInfo, action string) (*Hub, *Config, Paths, func() (json.RawMessage, bool)) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "agent-token", UIPassword: "admin-password"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var payload json.RawMessage
	sent := false
	conn.writeFn = func(msg *proto.Message) error {
		if msg.Action == action {
			payload, sent = msg.Payload, true
		}
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		delete(conn.pending, msg.ID)
		conn.pendingMu.Unlock()
		if ch != nil {
			ch <- &proto.Message{OK: true, Data: json.RawMessage(`{"result":"ok"}`)}
		}
		return nil
	}
	info.ID = "n"
	hub.nodes["n"] = &nodeEntry{info: info, conn: conn}
	return hub, cfg, paths, func() (json.RawMessage, bool) { return payload, sent }
}

func TestRemoveServiceForwardsSelectedFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		query   string
		capable bool
		status  int
		want    proto.RemovePayload
	}{
		"definition only":              {"", true, http.StatusOK, proto.RemovePayload{}},
		"definition only on old agent": {"", false, http.StatusOK, proto.RemovePayload{}},
		"files":                        {"?items=program,data-cache&revision=abc", true, http.StatusOK, proto.RemovePayload{Items: []string{"program", "data-cache"}, Revision: "abc"}},
		"files on old agent":           {"?items=program&revision=abc", false, http.StatusBadRequest, proto.RemovePayload{}},
	} {
		t.Run(name, func(t *testing.T) {
			hub, cfg, paths, sent := replyingHub(t, proto.NodeInfo{RemoveFiles: tc.capable}, proto.ActionRemove)
			r := httptest.NewRequest(http.MethodDelete, "http://console.example/api/nodes/n/services/app"+tc.query, nil)
			r.SetBasicAuth("admin", cfg.UIPassword)
			w := httptest.NewRecorder()
			NewHandler(hub, cfg, paths, nil).ServeHTTP(w, r)
			payload, ok := sent()
			if w.Code != tc.status || ok != (tc.status == http.StatusOK) {
				t.Fatalf("status=%d sent=%v body=%s", w.Code, ok, w.Body.String())
			}
			var got proto.RemovePayload
			if len(payload) > 0 {
				if err := json.Unmarshal(payload, &got); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("payload = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNacosInstallForwardsMode(t *testing.T) {
	database := map[string]string{"mode": "cluster", "db_type": "postgresql", "db_host": " db ", "db_port": "3306", "db_name": "nacos", "db_user": "u", "db_password": " p=1 ", "members": "10.0.0.1:8848\r\n 10.0.0.2:8848\n"}
	for name, tc := range map[string]struct {
		fields  map[string]string
		capable bool
		status  int
	}{
		"no mode on old agent": {nil, false, http.StatusOK},
		"cluster":              {database, true, http.StatusOK},
		"mode on old agent":    {map[string]string{"mode": "standalone"}, false, http.StatusBadRequest},
		"bad database port":    {map[string]string{"mode": "standalone", "db_type": "mysql", "db_host": "db", "db_port": "x"}, true, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			hub, cfg, paths, sent := replyingHub(t, proto.NodeInfo{NacosInstall: true, NacosMode: tc.capable, NacosDatabase: tc.capable}, proto.ActionNacosInstall)
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for key, value := range map[string]string{"name": "nacos", "major": "3", "port": "8848", "memory_mb": "512"} {
				_ = writer.WriteField(key, value)
			}
			for key, value := range tc.fields {
				_ = writer.WriteField(key, value)
			}
			file, _ := writer.CreateFormFile("file", "nacos-server.tar.gz")
			_, _ = file.Write([]byte("package"))
			_ = writer.Close()
			r := httptest.NewRequest(http.MethodPost, "http://console.example/api/nodes/n/nacos", &body)
			r.SetBasicAuth("admin", cfg.UIPassword)
			r.Header.Set("Content-Type", writer.FormDataContentType())
			w := httptest.NewRecorder()
			NewHandler(hub, cfg, paths, nil).ServeHTTP(w, r)
			payload, ok := sent()
			if w.Code != tc.status || ok != (tc.status == http.StatusOK) {
				t.Fatalf("status=%d sent=%v body=%s", w.Code, ok, w.Body.String())
			}
			if tc.status != http.StatusOK {
				return
			}
			var got proto.NacosInstallPayload
			if err := json.Unmarshal(payload, &got); err != nil {
				t.Fatal(err)
			}
			if tc.fields == nil {
				if got.Mode != "" || got.DB != nil || strings.Contains(string(payload), "members") {
					t.Fatalf("payload = %s", payload)
				}
				return
			}
			if got.Mode != "cluster" || got.DB == nil || *got.DB != (proto.NacosDatabase{Type: "postgresql", Host: "db", Port: 3306, Name: "nacos", User: "u", Password: " p=1 "}) || !reflect.DeepEqual(got.Members, []string{"10.0.0.1:8848", "10.0.0.2:8848"}) {
				t.Fatalf("payload = %+v", got)
			}
		})
	}
}

func TestNacosDatabaseRoutes(t *testing.T) {
	const good = `{"op":"test","db":{"type":"postgresql","host":"pg","port":5432,"name":"nacos","user":"u","password":"p"}}`
	for name, tc := range map[string]struct {
		method, path, body, role string
		capable                  bool
		status                   int
		service                  string
	}{
		"service":              {http.MethodPost, "services/n1/nacos/database", `{"op":"get","db":{"type":""}}`, "admin", true, http.StatusOK, "n1"},
		"before deployment":    {http.MethodPost, "nacos/database", good, "admin", true, http.StatusOK, ""},
		"no set without name":  {http.MethodPost, "nacos/database", `{"op":"set","db":{"type":""}}`, "admin", true, http.StatusBadRequest, ""},
		"old agent":            {http.MethodPost, "services/n1/nacos/database", good, "admin", false, http.StatusBadRequest, ""},
		"unknown field":        {http.MethodPost, "services/n1/nacos/database", `{"op":"get","sql":"x"}`, "admin", true, http.StatusBadRequest, ""},
		"get is not supported": {http.MethodGet, "services/n1/nacos/database", "", "admin", true, http.StatusMethodNotAllowed, ""},
		"operator":             {http.MethodPost, "services/n1/nacos/database", good, "operator", true, http.StatusOK, "n1"},
		"developer":            {http.MethodPost, "nacos/database", good, "developer", true, http.StatusOK, ""},
		"viewer":               {http.MethodPost, "services/n1/nacos/database", good, "viewer", true, http.StatusForbidden, ""},
		"viewer test":          {http.MethodPost, "nacos/database", good, "viewer", true, http.StatusForbidden, ""},
	} {
		t.Run(name, func(t *testing.T) {
			hub, cfg, paths, sent := replyingHub(t, proto.NodeInfo{NacosDatabase: tc.capable}, proto.ActionNacosDatabase)
			accounts, err := openAccounts(paths.UsersFile(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			user, password := "admin", cfg.UIPassword
			if tc.role != "admin" {
				user, password = "someone", "test-password-123"
				if err := accounts.create(user, tc.role, password); err != nil {
					t.Fatal(err)
				}
				if err := accounts.setNodeAccess(user, true, nil); err != nil {
					t.Fatal(err)
				}
			}
			r := httptest.NewRequest(tc.method, "http://console.example/api/nodes/n/"+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.SetBasicAuth(user, password)
			w := httptest.NewRecorder()
			newHandler(hub, cfg, paths, nil, accounts).ServeHTTP(w, r)
			payload, ok := sent()
			if w.Code != tc.status || ok != (tc.status == http.StatusOK) {
				t.Fatalf("status=%d sent=%v body=%s", w.Code, ok, w.Body.String())
			}
			if ok && strings.Contains(tc.body, `"pg"`) {
				var got proto.NacosDatabasePayload
				if err := json.Unmarshal(payload, &got); err != nil || got.DB.Host != "pg" || got.DB.Password != "p" {
					t.Fatalf("payload = %s %v", payload, err)
				}
			}
		})
	}
}
