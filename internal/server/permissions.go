package server

import (
	"net/http"
	"strings"
)

// operatorMayMutate is a strict allowlist. Operators manage node connections
// and services, but cannot reboot machines or manage accounts, databases,
// proxy settings, Agent binaries, or the controller itself.
func operatorMayMutate(method, path string) bool {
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

func roleMayMutate(role, method, path string) bool {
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
		return developerMayMutate(method, path)
	}
	return role == "operator" && operatorMayMutate(method, path)
}

func developerMayMutate(method, path string) bool {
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
	if parts[1] == "db" && len(parts) == 4 && (parts[3] == "data" || parts[3] == "query") {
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

func canManage(role string) bool                { return role == "admin" || role == "manager" }
func canOperate(role string) bool               { return canManage(role) || role == "operator" }
func canAddService(role string) bool            { return canOperate(role) || role == "developer" }
func canManageProxy(role string) bool           { return canManage(role) || role == "developer" }
func canRebootMachine(role string) bool         { return canManage(role) }
func canManageAccounts(role string) bool        { return canManage(role) }
func canManageFilesAndBackups(role string) bool { return canOperate(role) || role == "developer" }
func canAddMachine(role string) bool            { return canOperate(role) || role == "developer" }
