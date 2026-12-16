package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestDeveloperCanAddNodesAndServicesAndManageProxyFilesAndBackups(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.create("dev1", "developer", "developer-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.setNodeAccess("dev1", true, nil); err != nil {
		t.Fatal(err)
	}
	hub := NewHub("token", paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	var actions []string
	var dbSet proto.DBConn
	var dbRename proto.DBRenamePayload
	dbType := "mysql"
	conn.writeFn = func(m *proto.Message) error {
		actions = append(actions, m.Action)
		conn.pendingMu.Lock()
		ch := conn.pending[m.ID]
		delete(conn.pending, m.ID)
		conn.pendingMu.Unlock()
		data := json.RawMessage(`{"result":"ok"}`)
		if m.Action == proto.ActionDBSet {
			var sent proto.DBConn
			if err := json.Unmarshal(m.Payload, &sent); err != nil {
				return err
			}
			dbSet = sent
		}
		if m.Action == proto.ActionDBRename {
			if err := json.Unmarshal(m.Payload, &dbRename); err != nil {
				return err
			}
		}
		if m.Action == proto.ActionDBList {
			data, _ = json.Marshal(map[string]any{"conns": []proto.DBConn{{Name: "main", Type: dbType, Revision: "r1"}}})
		}
		ch <- &proto.Message{OK: true, Data: data}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", ExistingServices: true, NacosManage: true, BackupDelete: true, BackupNotes: true, WebBackups: true, WebRollback: true}, conn: conn}
	dialer := NewDialer(hub, "token", paths.DialAgents(), nil)
	h := newHandler(hub, &Config{Token: "token"}, paths, dialer, accounts)
	request := func(method, route, body string) int {
		t.Helper()
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.SetBasicAuth("dev1", "developer-password-123")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	proxy := h.(*handlerWithConsoles).consoles.api.dbProxy
	active, err := proxy.Start("n", "main", []string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := request(http.MethodPost, "/api/nodes/n/db/main/rename", `{"name":"renamed","type":"mysql","host":"db-new","port":3306,"revision":"r1"}`); got != http.StatusConflict {
		t.Fatalf("active database proxy did not block rename: %d", got)
	}
	proxy.Stop(active.ID)
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/api/nodes/n/services", `{}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/existing-service", `{}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/nginx/exec", `{"op":"test"}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/services/app/backups/note", `{"file":"20261019-120000.jar","note":"old"}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/services/app/webdir/backup", `{"scope":"web:0"}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/services/app/webdir/rollback", `{"scope":"web:0","file":"20261019-120000.000000000-0123456789abcdef.zip","expected_path":"/backup/test.zip"}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/services/app/logs/clear", `{}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/services/nacos/nacos", `{"op":"namespaces","major":3,"port":8848,"username":"nacos","password":"secret"}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/agentlog/clear", `{}`, http.StatusForbidden},
		{http.MethodPost, "/api/nodes/n/db", `{"name":"new","type":"mysql","host":"127.0.0.1","port":3306,"create_only":false}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/db", `{"name":"main","type":"mysql","host":"127.0.0.1","port":3306}`, http.StatusConflict},
		{http.MethodPost, "/api/nodes/n/db", `{"name":"main","type":"mysql","host":"db-new","port":3306,"revision":"r1","create_only":true}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/db", `{"name":"main","type":"mysql","host":"db-stale","port":3306,"revision":"old"}`, http.StatusConflict},
		{http.MethodPost, "/api/nodes/n/db", `{"name":"missing","type":"mysql","host":"db-new","port":3306,"revision":"r1"}`, http.StatusConflict},
		{http.MethodPost, "/api/nodes/n/db/main/rename", `{"name":"renamed","type":"mysql","host":"db-new","port":3306,"revision":"r1"}`, http.StatusOK},
		{http.MethodPost, "/api/nodes/n/db/main/rename", `{"name":"renamed","type":"mysql","host":"db-new","port":3306}`, http.StatusBadRequest},
		{http.MethodDelete, "/api/nodes/n/db/main", `{}`, http.StatusForbidden},
		{http.MethodPost, "/api/nodes/n/db/main/ping", `{}`, http.StatusForbidden},
		{http.MethodPost, "/api/nodes/n/reboot", `{}`, http.StatusForbidden},
		{http.MethodDelete, "/api/nodes/n/services/app", `{}`, http.StatusForbidden},
		{http.MethodPost, "/api/server/upgrade", `{}`, http.StatusForbidden},
	} {
		if got := request(tc.method, tc.path, tc.body); got != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, got, tc.want)
		}
		if strings.Contains(tc.body, `"name":"new"`) && (dbSet.Name != "new" || !dbSet.CreateOnly || dbSet.Revision != "") {
			t.Fatalf("developer database creation was not restricted: %+v", dbSet)
		}
	}
	if dbSet.Name != "main" || dbSet.CreateOnly || dbSet.Revision != "r1" || dbSet.Host != "db-new" {
		t.Fatalf("developer database edit was not revision checked: %+v", dbSet)
	}
	if dbRename.OldName != "main" || dbRename.Conn.Name != "renamed" || dbRename.Conn.Revision != "r1" {
		t.Fatalf("developer database rename was not forwarded safely: %+v", dbRename)
	}
	if got := request(http.MethodPost, "/api/nodes/n/db/main/query", `{"query":"UPDATE users SET enabled = 1 WHERE id = 1","expected":"r1"}`); got != http.StatusOK {
		t.Fatalf("developer SQL status = %d", got)
	}
	dbType = "oracle"
	if got := request(http.MethodPost, "/api/nodes/n/db/main/query", `{"query":"UPDATE USERS SET ENABLED = 1 WHERE ID = 1","expected":"r1"}`); got != http.StatusOK {
		t.Fatalf("developer Oracle SQL status = %d", got)
	}
	dbType = "dm"
	if got := request(http.MethodPost, "/api/nodes/n/db/main/query", `{"query":"UPDATE USERS SET ENABLED = 1 WHERE ID = 1","expected":"r1"}`); got != http.StatusOK {
		t.Fatalf("developer Dameng SQL status = %d", got)
	}
	for _, sqlKind := range []string{"mariadb", "sqlite"} {
		dbType = sqlKind
		if got := request(http.MethodPost, "/api/nodes/n/db/main/query", `{"query":"SELECT 1","expected":"r1"}`); got != http.StatusOK {
			t.Fatalf("developer %s SQL status = %d", sqlKind, got)
		}
	}
	// Developer MUST NOT create, edit, convert, or rename any sqlite connection (403 Forbidden),
	// while still being allowed to query an admin-configured sqlite connection above.
	dbType = "mysql"
	beforeSQLiteBan := len(actions)
	if got := request(http.MethodPost, "/api/nodes/n/db", `{"name":"sneaky-sqlite","type":"sqlite","db_name":"/opt/app/data.db"}`); got != http.StatusForbidden {
		t.Fatalf("developer create sqlite connection status = %d, want 403", got)
	}
	if got := request(http.MethodPost, "/api/nodes/n/db/main/rename", `{"name":"mysql-to-sqlite","type":"sqlite","db_name":"/opt/app/data.db","revision":"r1"}`); got != http.StatusForbidden {
		t.Fatalf("developer rename mysql into sqlite status = %d, want 403", got)
	}
	if len(actions) != beforeSQLiteBan {
		t.Fatalf("developer sqlite create/convert reached Agent: %v", actions[beforeSQLiteBan:])
	}
	dbType = "sqlite"
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/api/nodes/n/db", `{"name":"main","type":"sqlite","db_name":"/opt/app/other.db","revision":"r1"}`},
		{"/api/nodes/n/db", `{"name":"main","type":"mysql","host":"127.0.0.1","port":3306,"revision":"r1"}`},
		{"/api/nodes/n/db", `{"name":"main","type":"mysql","host":"127.0.0.1","port":3306}`},
		{"/api/nodes/n/db/main/rename", `{"name":"renamed-sqlite","type":"sqlite","db_name":"/opt/app/data.db","revision":"r1"}`},
		{"/api/nodes/n/db/main/rename", `{"name":"renamed-as-mysql","type":"mysql","host":"127.0.0.1","port":3306,"revision":"r1"}`},
	} {
		beforeEdit := len(actions)
		if got := request(http.MethodPost, tc.path, tc.body); got != http.StatusForbidden {
			t.Fatalf("developer modify/rename existing sqlite (%s %s) = %d, want 403", tc.path, tc.body, got)
		}
		for _, act := range actions[beforeEdit:] {
			if act == proto.ActionDBSet || act == proto.ActionDBRename {
				t.Fatalf("forbidden developer sqlite mutation forwarded %s to Agent", act)
			}
		}
	}
	for _, nonSQLKind := range []string{"mongodb", "cache"} {
		dbType = nonSQLKind
		beforeNonSQL := len(actions)
		if got := request(http.MethodPost, "/api/nodes/n/db/main/query", `{"query":"{\"ping\":1}","expected":"r1"}`); got != http.StatusForbidden {
			t.Fatalf("developer %s query status = %d, want 403", nonSQLKind, got)
		}
		if len(actions) != beforeNonSQL+1 || actions[len(actions)-1] != proto.ActionDBList {
			t.Fatalf("forbidden %s command reached Agent: %v", nonSQLKind, actions[beforeNonSQL:])
		}
	}
	dbType = "mysql"
	beforeStale := len(actions)
	if got := request(http.MethodPost, "/api/nodes/n/db/main/query", `{"query":"DELETE FROM users WHERE id = 1","expected":"old"}`); got != http.StatusConflict {
		t.Fatalf("developer stale SQL connection status = %d", got)
	}
	if len(actions) != beforeStale+1 || actions[len(actions)-1] != proto.ActionDBList {
		t.Fatalf("stale SQL reached Agent: %v", actions[beforeStale:])
	}
	dbType = "redis"
	before := len(actions)
	if got := request(http.MethodPost, "/api/nodes/n/db/main/query", `{"query":"FLUSHDB","expected":"r1"}`); got != http.StatusForbidden {
		t.Fatalf("developer Redis command status = %d", got)
	}
	if len(actions) != before+1 || actions[len(actions)-1] != proto.ActionDBList {
		t.Fatalf("forbidden Redis command reached Agent: %v", actions[before:])
	}
	dbType = "mysql"
	if got := request(http.MethodPost, "/api/nodes/n/db/missing/query", `{"query":"DELETE FROM users"}`); got != http.StatusForbidden {
		t.Fatalf("developer unknown SQL connection status = %d", got)
	}
	if got := request(http.MethodPost, "/api/dial", `{"endpoint":"127.0.0.1:1"}`); got != http.StatusOK {
		t.Fatalf("developer add machine status = %d", got)
	}
	if got := request(http.MethodPost, "/api/dial/remove", `{"endpoint":"127.0.0.1:1"}`); got != http.StatusForbidden {
		t.Fatalf("developer removed machine: %d", got)
	}
	if err := dialer.Remove("127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{proto.ActionAdd, proto.ActionAddExisting, proto.ActionNginxExec, proto.ActionSetBackupNote, proto.ActionWebBackup, proto.ActionWebRollback, proto.ActionClearLogs, proto.ActionNacosManage, proto.ActionDBSet, proto.ActionDBQuery} {
		found := false
		for _, action := range actions {
			if action == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("developer action %s was not forwarded: %v", want, actions)
		}
	}
}
