// Code copied verbatim from the pre-route-table permission helpers. It is the
// reference the route table must reproduce exactly; do not edit.
package server

import (
	"net/http"
	"strings"
)

func legacyOperatorMayMutate(method, path string) bool {
	if method == http.MethodPost && (path == "/api/dial" || path == "/api/dial/cert" || path == "/api/dial/remove" || path == "/api/dial/reconnect") {
		return true
	}
	if !strings.HasPrefix(path, "/api/nodes/") {
		return false
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/nodes/"), "/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		return len(parts) == 1 && parts[0] != "" && method == http.MethodDelete
	}
	if method == http.MethodPost && len(parts) == 2 && (parts[1] == "label" || parts[1] == "tomcat" || parts[1] == "nacos" || parts[1] == "binary-service" || parts[1] == "existing-service" || parts[1] == "jar-preflight") {
		return true
	}
	if method == http.MethodPut && len(parts) == 2 && parts[1] == "machine-env" {
		return true
	}
	if method == http.MethodPost && len(parts) == 3 && parts[1] == "existing-service" && parts[2] == "inspect" {
		return true
	}
	if parts[1] == "services" && (method == http.MethodPost || method == http.MethodPut || method == http.MethodDelete) {
		return true
	}
	return false
}

func legacyRoleMayMutate(role, method, path string) bool {
	if method == http.MethodPost && path == "/api/operations/mine/cancel" {
		return role != ""
	}
	if role == "admin" {
		return true
	}
	if role == "manager" {
		return !strings.HasPrefix(path, "/api/server/") && path != "/api/dial/legacy" && path != "/api/audit/clear"
	}
	if method == http.MethodPost && (path == "/api/logout" || path == "/api/users/password") {
		return role == "viewer" || role == "operator" || role == "developer"
	}
	if role == "developer" {
		return legacyDeveloperMayMutate(method, path)
	}
	return role == "operator" && legacyOperatorMayMutate(method, path)
}

func legacyDeveloperMayMutate(method, path string) bool {
	if method == http.MethodPost && (path == "/api/dial" || path == "/api/dial/cert" || path == "/api/dial/reconnect") {
		return true
	}
	if !strings.HasPrefix(path, "/api/nodes/") {
		return false
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/nodes/"), "/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		return false
	}
	if parts[1] == "nginx" && (method == http.MethodPost || method == http.MethodPut || method == http.MethodDelete) {
		return true
	}
	if len(parts) == 5 && parts[1] == "services" && parts[3] == "remote-web" && method == http.MethodDelete {
		return true
	}
	if method == http.MethodPut && len(parts) == 3 && parts[1] == "services" && parts[2] != "" {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	if len(parts) == 4 && parts[1] == "services" && parts[2] != "" && parts[3] == "nacos" {
		return true
	}
	if len(parts) == 2 && (parts[1] == "services" || parts[1] == "tomcat" || parts[1] == "nacos" || parts[1] == "binary-service" || parts[1] == "existing-service" || parts[1] == "jar-preflight" || parts[1] == "db") {
		return true
	}
	if len(parts) == 3 && parts[1] == "existing-service" && parts[2] == "inspect" {
		return true
	}
	if len(parts) < 4 {
		return false
	}
	if parts[1] == "db" && len(parts) == 4 && (parts[3] == "data" || parts[3] == "query" || parts[3] == "rename") {
		return true
	}
	if parts[1] != "services" || parts[2] == "" {
		return false
	}
	if len(parts) == 4 {
		switch parts[3] {
		case "start", "stop", "restart", "jar", "file", "rollback", "remote-web", "console":
			return true
		}
	}
	if len(parts) == 5 && parts[3] == "backups" && (parts[4] == "note" || parts[4] == "delete") {
		return true
	}
	if len(parts) == 5 && parts[3] == "logs" && parts[4] == "clear" {
		return true
	}
	if len(parts) == 5 && parts[3] == "webdir" {
		switch parts[4] {
		case "backup", "rollback", "rename":
			return true
		}
	}
	if len(parts) == 6 && parts[3] == "webdir" && parts[4] == "backups" && (parts[5] == "note" || parts[5] == "delete") {
		return true
	}
	if len(parts) == 5 && parts[3] == "files" {
		switch parts[4] {
		case "read", "write", "mkdir", "rename", "move", "delete":
			return true
		}
	}
	return false
}

func legacyRoleActionForRoute(method, path string) string {
	if path == "/api/db-proxy" {
		return "database.proxy"
	}
	if path == "/api/logout" || path == "/api/users/password" || path == "/api/operations/mine/cancel" {
		return ""
	}
	if strings.HasPrefix(path, "/api/users") {
		return "accounts.manage"
	}
	if strings.HasPrefix(path, "/api/operations/") {
		return "operations.cancel"
	}
	if path == "/api/dial" || path == "/api/dial/cert" || path == "/api/dial/reconnect" {
		return "machine.add"
	}
	if path == "/api/dial/reboot" {
		return "machine.reboot"
	}
	if strings.HasPrefix(path, "/api/dial/") {
		return "machine.remove"
	}
	if strings.HasPrefix(path, "/api/node-groups") {
		return "machine.group"
	}
	if path == "/api/agents/upgrade" {
		return "agent.upgrade"
	}
	if !strings.HasPrefix(path, "/api/nodes/") {
		return ""
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/nodes/"), "/"), "/")
	if len(parts) < 2 {
		return "machine.remove"
	}
	switch parts[1] {
	case "reboot":
		return "machine.reboot"
	case "machine-env":
		return "machine.env"
	case "system-time":
		return "machine.time"
	case "terminal":
		return "machine.terminal"
	case "machine-files":
		return "machine.files"
	case "web-proxy":
		return "machine.web"
	case "agent":
		return "agent.upgrade"
	case "group":
		return "machine.group"
	case "label":
		return "machine.add"
	case "nginx":
		return "proxy.manage"
	case "db":
		if len(parts) >= 4 && parts[3] == "query" {
			return "database.query"
		}
		return "database.manage"
	case "jdks":
		return "jdk.manage"
	case "agentlog":
		return "service.logs"
	case "jar-preflight":
		return "service.jar"
	case "tomcat":
		return "service.add.tomcat"
	case "nacos":
		return "service.add.nacos"
	case "binary-service":
		return "service.add.cache|service.add.storage"
	case "containers":
		return "service.add.container"
	case "existing-service":
		return "service.add.existing"
	case "services":
		if len(parts) == 2 {
			return "service.add"
		}
		if len(parts) == 3 {
			return "service.edit"
		}
		if len(parts) >= 4 {
			switch parts[3] {
			case "start", "stop", "restart":
				return "service.control"
			case "jar":
				return "service.jar"
			case "rollback", "backups":
				return "service.backup"
			case "logs":
				return "service.logs"
			case "console":
				return "service.console"
			case "webdir":
				if len(parts) >= 5 && (parts[4] == "backup" || parts[4] == "rollback" || parts[4] == "backups") {
					return "service.backup"
				}
				return "service.file"
			case "file", "files", "remote-web":
				return "service.file"
			case "nacos":
				return "service.edit"
			}
		}
	}
	_ = method
	return ""
}

func legacyRoleMenuForRoute(path string) string {
	if path == "/api/db-proxy" {
		return "database"
	}
	if path == "/api/dial" {
		return "machines"
	}
	if path == "/api/operations/mine" {
		return ""
	}
	if strings.HasPrefix(path, "/api/users") || strings.HasPrefix(path, "/api/roles") {
		return "accounts"
	}
	if strings.HasPrefix(path, "/api/audit") || strings.HasPrefix(path, "/api/operations") {
		return "operations"
	}
	if strings.HasPrefix(path, "/api/server/logs") {
		return "logs"
	}
	if !strings.HasPrefix(path, "/api/nodes/") {
		return ""
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/nodes/"), "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	switch parts[1] {
	case "machine-files":
		return "" // Independent action permission guards these routes.
	case "web-proxy":
		return "" // Independent action permission guards these routes.
	case "db":
		return "database"
	case "nginx":
		return "proxy"
	case "jdks":
		return "jdk"
	case "agentlog":
		return "logs"
	case "sysinfo":
		return "monitoring"
	case "services":
		if len(parts) >= 4 && parts[3] == "logs" {
			return "logs"
		}
		if len(parts) >= 4 && (parts[3] == "files" || parts[3] == "backups" || parts[3] == "webdir") {
			return "files"
		}
	}
	return ""
}

func legacyUploadRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if r.URL.Path == "/api/agents/upgrade" || r.URL.Path == "/api/server/upgrade" {
		return true
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/nodes/"), "/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/nodes/") || len(parts) < 2 || parts[0] == "" {
		return false
	}
	return (len(parts) == 2 && (parts[1] == "agent" || parts[1] == "jdks" || parts[1] == "nacos" || parts[1] == "binary-service")) ||
		(len(parts) == 3 && parts[1] == "machine-files" && parts[2] == "upload") ||
		(len(parts) == 3 && parts[1] == "nginx" && parts[2] == "upload") ||
		(len(parts) == 4 && parts[1] == "services" && (parts[3] == "jar" || parts[3] == "file"))
}
