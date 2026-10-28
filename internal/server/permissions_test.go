package server

import (
	"net/http"
	"testing"
)

func TestRolePermissionBoundaries(t *testing.T) {
	for _, role := range []string{"admin", "manager", "operator", "developer", "viewer"} {
		if !validAccountRole(role) {
			t.Fatalf("role %s cannot be persisted", role)
		}
	}
	cases := []struct {
		role, method, path string
		want               bool
	}{
		{"admin", http.MethodPost, "/api/users", true},
		{"manager", http.MethodPost, "/api/users", true},
		{"manager", http.MethodPost, "/api/users/worker/role", true},
		{"manager", http.MethodPost, "/api/users/password", true},
		{"manager", http.MethodPost, "/api/server/upgrade", false},
		{"manager", http.MethodPost, "/api/operations/1/cancel", true},
		{"manager", http.MethodPost, "/api/nodes/n/agent", true},
		{"manager", http.MethodPost, "/api/dial/legacy", false},
		{"operator", http.MethodPost, "/api/nodes/n/reboot", false},
		{"operator", http.MethodPost, "/api/nodes/n/reboot/cancel", false},
		{"operator", http.MethodPost, "/api/users", false},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/start", true},
		{"developer", http.MethodPost, "/api/dial", true},
		{"developer", http.MethodPost, "/api/dial/remove", false},
		{"developer", http.MethodPost, "/api/nodes/n/services", true},
		{"developer", http.MethodPost, "/api/nodes/n/nacos", true},
		{"operator", http.MethodPost, "/api/nodes/n/nacos", true},
		{"viewer", http.MethodPost, "/api/nodes/n/nacos", false},
		{"developer", http.MethodPost, "/api/nodes/n/binary-service", true},
		{"developer", http.MethodPost, "/api/nodes/n/services/nacos/nacos", true},
		{"operator", http.MethodPost, "/api/nodes/n/services/nacos/nacos", true},
		{"viewer", http.MethodPost, "/api/nodes/n/services/nacos/nacos", false},
		{"operator", http.MethodPost, "/api/nodes/n/binary-service", true},
		{"viewer", http.MethodPost, "/api/nodes/n/binary-service", false},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/remote-web", true},
		{"developer", http.MethodDelete, "/api/nodes/n/services/s/remote-web/link-id", true},
		{"viewer", http.MethodPost, "/api/nodes/n/services/s/remote-web", false},
		{"developer", http.MethodPost, "/api/nodes/n/existing-service", true},
		{"developer", http.MethodPost, "/api/nodes/n/tomcat", true},
		{"developer", http.MethodPut, "/api/nodes/n/services/s", true},
		{"developer", http.MethodPost, "/api/nodes/n/nginx/write", true},
		{"developer", http.MethodPost, "/api/nodes/n/nginx/exec", true},
		{"developer", http.MethodPost, "/api/nodes/n/nginx/rename-dir", true},
		{"developer", http.MethodPost, "/api/nodes/n/nginx/rename-file", true},
		{"developer", http.MethodPost, "/api/nodes/n/nginx/delete-dir", true},
		{"operator", http.MethodPost, "/api/nodes/n/nginx/delete-dir", false},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/backups/note", true},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/backups/delete", true},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/rollback", true},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/webdir/rollback", true},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/jar", true},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/files/write", true},
		{"developer", http.MethodPost, "/api/nodes/n/db/main/data", true},
		{"developer", http.MethodPost, "/api/nodes/n/db", true},
		{"developer", http.MethodPost, "/api/nodes/n/db/main/query", true},
		{"developer", http.MethodDelete, "/api/nodes/n/db/main", false},
		{"developer", http.MethodPost, "/api/nodes/n/db/main/ping", false},
		{"developer", http.MethodPost, "/api/nodes/n/services/s/logs/clear", true},
		{"developer", http.MethodPost, "/api/nodes/n/agentlog/clear", false},
		{"developer", http.MethodPost, "/api/server/logs/clear", false},
		{"developer", http.MethodPost, "/api/nodes/n/reboot", false},
		{"developer", http.MethodDelete, "/api/nodes/n/services/s", false},
		{"viewer", http.MethodPost, "/api/nodes/n/services/s/start", false},
		{"viewer", http.MethodPost, "/api/users/password", true},
	}
	for _, tc := range cases {
		if got := roleMayMutate(tc.role, tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s %s: got %v, want %v", tc.role, tc.method, tc.path, got, tc.want)
		}
	}
}
