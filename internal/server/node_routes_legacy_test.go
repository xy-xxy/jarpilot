package server

import "net/http"

// legacyNodeRoute is the condition chain of handleNode before the dispatch
// table (0.63.0), with each handler call replaced by the "pattern|method" of
// the table entry that must take its place. "" means 404.
func legacyNodeRoute(method string, parts []string) string {
	r := struct{ Method string }{method}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "web-proxy" {
		return "web-proxy|"
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "web-proxy" && parts[2] == "close" {
		return "web-proxy/close|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "metrics" {
		return "metrics|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "terminal" {
		return "terminal|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "machine-files" {
		return "machine-files|"
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "machine-files" && parts[2] == "download" {
		return "machine-files/download|"
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "machine-files" && parts[2] == "download-folder" {
		return "machine-files/download-folder|"
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "machine-files" && parts[2] == "upload" {
		return "machine-files/upload|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "system-time" {
		return "system-time|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "machine-env" {
		return "machine-env|"
	}
	if len(parts) >= 4 && parts[0] != "" && parts[1] == "services" && parts[2] != "" && parts[3] == "remote-web" {
		return "services/+/remote-web/**|"
	}
	if len(parts) == 4 && parts[0] != "" && parts[1] == "services" && parts[2] != "" && parts[3] == "nacos" {
		return "services/+/nacos|"
	}
	if len(parts) == 4 && parts[0] != "" && parts[1] == "services" && parts[2] != "" && parts[3] == "console" {
		return "services/+/console|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "group" {
		return "group|"
	}
	if len(parts) == 1 && parts[0] != "" && r.Method == http.MethodDelete {
		return "|DELETE"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "label" && r.Method == http.MethodPost {
		return "label|POST"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "reboot" && r.Method == http.MethodGet {
		return "reboot|GET"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "reboot" && r.Method == http.MethodPost {
		return "reboot|POST"
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "reboot" && parts[2] == "cancel" && r.Method == http.MethodPost {
		return "reboot/cancel|POST"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "sysinfo" && r.Method == http.MethodGet {
		return "sysinfo|GET"
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "nginx" {
		return "nginx/**|"
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "existing-service" {
		return "existing-service/**|"
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "db" {
		return "db/**|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "tomcat" && r.Method == http.MethodPost {
		return "tomcat|POST"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "nacos" && r.Method == http.MethodPost {
		return "nacos|POST"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "binary-service" && r.Method == http.MethodPost {
		return "binary-service|POST"
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "jdks" {
		return "jdks/**|"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "agent" && r.Method == http.MethodPost {
		return "agent|POST"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "jar-preflight" && r.Method == http.MethodPost {
		return "jar-preflight|POST"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "agentlog" && r.Method == http.MethodGet {
		return "agentlog|GET"
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "export" && r.Method == http.MethodGet {
		return "export|GET"
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "agentlog" && parts[2] == "clear" {
		return "agentlog/clear|"
	}
	if len(parts) < 2 || parts[0] == "" || parts[1] != "services" {
		return ""
	}
	switch {
	case len(parts) == 5 && parts[3] == "logs" && parts[4] == "clear":
		return "services/*/logs/clear|"
	case len(parts) == 2 && r.Method == http.MethodGet:
		return "services|GET"
	case len(parts) == 2 && r.Method == http.MethodPost:
		return "services|POST"
	case len(parts) == 3 && r.Method == http.MethodGet:
		return "services/*|GET"
	case len(parts) == 3 && r.Method == http.MethodPut:
		return "services/*|PUT"
	case len(parts) == 3 && r.Method == http.MethodDelete:
		return "services/*|DELETE"
	case len(parts) == 4 && r.Method == http.MethodPost &&
		(parts[3] == "start" || parts[3] == "stop" || parts[3] == "restart"):
		return "services/*/" + parts[3] + "|POST"
	case len(parts) == 4 && r.Method == http.MethodGet && parts[3] == "logs":
		return "services/*/logs|GET"
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "jar":
		return "services/*/jar|POST"
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "file":
		return "services/*/file|POST"
	case len(parts) == 4 && r.Method == http.MethodGet && parts[3] == "files":
		return "services/*/files|GET"
	case len(parts) == 5 && parts[3] == "backups" && parts[4] == "delete":
		return "services/*/backups/delete|"
	case len(parts) == 5 && parts[3] == "backups" && parts[4] == "note":
		return "services/*/backups/note|"
	case len(parts) == 6 && parts[3] == "webdir" && parts[4] == "backups" && parts[5] == "delete":
		return "services/*/webdir/backups/delete|"
	case len(parts) == 6 && parts[3] == "webdir" && parts[4] == "backups" && parts[5] == "note":
		return "services/*/webdir/backups/note|"
	case len(parts) == 5 && parts[3] == "webdir" && parts[4] == "rollback":
		return "services/*/webdir/rollback|"
	case len(parts) == 5 && parts[3] == "webdir" && (parts[4] == "backup" || parts[4] == "backups"):
		return "services/*/webdir/" + parts[4] + "|"
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "webdir" && parts[4] == "rename":
		return "services/*/webdir/rename|POST"
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "read":
		return "services/*/files/read|POST"
	case len(parts) == 5 && parts[3] == "files" && parts[4] == "download":
		return "services/*/files/download|"
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "rename":
		return "services/*/files/rename|POST"
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "mkdir":
		return "services/*/files/mkdir|POST"
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "move":
		return "services/*/files/move|POST"
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "delete":
		return "services/*/files/delete|POST"
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "write":
		return "services/*/files/write|POST"
	case len(parts) == 4 && r.Method == http.MethodGet && parts[3] == "backups":
		return "services/*/backups|GET"
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "rollback":
		return "services/*/rollback|POST"
	default:
		return ""
	}
}
