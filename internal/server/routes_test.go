package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// routeSamplePaths enumerates real endpoints plus nearby edge cases: empty
// node IDs and service names, trailing slashes, extra and unknown segments.
func routeSamplePaths() []string {
	seen := map[string]bool{}
	var out []string
	add := func(path string) {
		for _, p := range []string{path, path + "/"} {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	for _, p := range []string{
		"/", "/api", "/api/", "/api/me", "/api/login", "/api/logout", "/api/users", "/api/users/password", "/api/users/bob",
		"/api/users/bob/nodes", "/api/usersx", "/api/roles", "/api/roles/dev", "/api/rolesx", "/api/db-proxy", "/api/db-proxy/x",
		"/api/audit", "/api/audit/clear", "/api/auditx", "/api/operations", "/api/operations/", "/api/operations/mine",
		"/api/operations/mine/cancel", "/api/operations/42/cancel", "/api/operationsx", "/api/agents/upgrade", "/api/agents",
		"/api/dial", "/api/dial/", "/api/dial/cert", "/api/dial/remove", "/api/dial/reconnect", "/api/dial/legacy",
		"/api/dial/reboot", "/api/dial/other", "/api/dialx", "/api/server/info", "/api/server/logs", "/api/server/logs/clear",
		"/api/server/upgrade", "/api/server/upgrade/status", "/api/server", "/api/serverx", "/api/nodes", "/api/nodes/",
		"/api/node-groups", "/api/node-groups/g1", "/api/files/abc", "/api/crypto/key", "/ws/agent",
	} {
		add(p)
	}
	subs := []string{"", "reboot", "machine-env", "system-time", "terminal", "machine-files", "web-proxy", "agent", "group",
		"label", "nginx", "db", "jdks", "agentlog", "jar-preflight", "tomcat", "nacos", "binary-service", "existing-service",
		"sysinfo", "services", "export", "unknown"}
	level2 := []string{"", "app", "upload", "inspect", "query", "cancel", "close", "download", "download-folder", "clear",
		"console", "logs", "files", "reload", "status", "certs", "x"}
	level3 := []string{"", "query", "data", "rename", "start", "stop", "restart", "jar", "file", "files", "rollback",
		"backups", "logs", "console", "webdir", "remote-web", "nacos", "unknown", "x"}
	level4 := []string{"", "note", "delete", "clear", "backup", "rollback", "rename", "backups", "read", "write", "mkdir",
		"move", "download", "link", "x"}
	level5 := []string{"", "note", "delete", "x"}
	for _, node := range []string{"n", ""} {
		base := "/api/nodes/" + node
		add(base)
		for _, sub := range subs {
			add(base + "/" + sub)
			for _, a := range level2 {
				add(base + "/" + sub + "/" + a)
				for _, b := range level3 {
					add(base + "/" + sub + "/" + a + "/" + b)
					if sub != "services" && sub != "db" {
						continue
					}
					for _, c := range level4 {
						add(base + "/" + sub + "/" + a + "/" + b + "/" + c)
						for _, d := range level5 {
							add(base + "/" + sub + "/" + a + "/" + b + "/" + c + "/" + d)
						}
					}
				}
			}
		}
	}
	return out
}

// Deliberate changes since the legacy helpers, so that every button a role is
// shown works for it:
//   - signing out and changing one's own password are open to every account,
//     custom roles included;
//   - whoever may add machines (developers too) may label them;
//   - a JAR rollback belongs to "更新与回滚 JAR" as well as to backups;
//   - the backup taken before a front-end upload belongs to uploading files too;
//   - the JAR preflight also serves adding and registering JAR services.
func ownSessionPath(path string) bool { return path == "/api/logout" || path == "/api/users/password" }

func intendedNodeParts(path string) []string {
	if !strings.HasPrefix(path, "/api/nodes/") {
		return nil
	}
	return strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/nodes/"), "/"), "/")
}

func intendedRoleActionForRoute(method, path string) string {
	parts := intendedNodeParts(path)
	switch {
	case len(parts) >= 2 && parts[1] == "jar-preflight":
		return "service.jar|service.add|service.add.existing"
	case len(parts) >= 4 && parts[1] == "services" && parts[3] == "rollback":
		return "service.jar|service.backup"
	case len(parts) == 5 && parts[1] == "services" && parts[2] != "" && parts[3] == "webdir" && parts[4] == "backup":
		return "service.file|service.backup"
	}
	return legacyRoleActionForRoute(method, path)
}

func intendedRoleMayMutate(role, method, path string) bool {
	if method == http.MethodPost && ownSessionPath(path) {
		return role != ""
	}
	if parts := intendedNodeParts(path); role == "developer" && method == http.MethodPost && len(parts) == 2 && parts[0] != "" && parts[1] == "label" {
		return true
	}
	return legacyRoleMayMutate(role, method, path)
}

func TestRouteTableMatchesLegacyPermissions(t *testing.T) {
	methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete}
	roles := []string{"", "admin", "manager", "operator", "developer", "viewer", "custom"}
	paths := routeSamplePaths()
	failures := 0
	report := func(format string, args ...any) {
		failures++
		if failures <= 40 {
			t.Errorf(format, args...)
		}
	}
	for _, path := range paths {
		if got, want := roleMenuForRoute(path), legacyRoleMenuForRoute(path); got != want {
			report("menu(%q) = %q, legacy %q", path, got, want)
		}
		for _, method := range methods {
			if got, want := roleActionForRoute(method, path), intendedRoleActionForRoute(method, path); got != want {
				report("action(%s %q) = %q, legacy %q", method, path, got, want)
			}
			r := httptest.NewRequest(method, "http://jarpilot.test/", nil)
			r.URL.Path = path
			if got, want := uploadRequest(r), legacyUploadRequest(r); got != want {
				report("upload(%s %q) = %v, legacy %v", method, path, got, want)
			}
			if got, want := routeOpenToAll(method, path), method == http.MethodPost && (path == "/api/operations/mine/cancel" || ownSessionPath(path)); got != want {
				report("openToAll(%s %q) = %v, legacy %v", method, path, got, want)
			}
			for _, role := range roles {
				if got, want := roleMayMutate(role, method, path), intendedRoleMayMutate(role, method, path); got != want {
					report("roleMayMutate(%s, %s %q) = %v, legacy %v", role, method, path, got, want)
				}
			}
		}
	}
	if failures > 0 {
		t.Fatalf("%d differences across %d paths", failures, len(paths))
	}
	t.Logf("compared %d paths", len(paths))
}

// Every API path the browser UI calls must be declared in the route table, so
// new endpoints cannot silently fall back to admin/manager-only defaults.
func TestRouteTableCoversUIEndpoints(t *testing.T) {
	data, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	scripts, _ := filepath.Glob("web/app/*.js")
	if len(scripts) == 0 {
		t.Fatal("no console scripts found")
	}
	for _, script := range scripts {
		content, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, content...)
	}
	literal := regexp.MustCompile("[`'\"](/api/[^`'\"?#\\s]*)")
	template := regexp.MustCompile(`\$\{[^}]*\}`)
	unknown := map[string]bool{}
	for _, match := range literal.FindAllStringSubmatch(string(data), -1) {
		path := template.ReplaceAllString(match[1], "x")
		path = strings.TrimRight(path, "/")
		if strings.HasSuffix(path, "x") && strings.Count(path, "/") <= 2 {
			continue // a prefix concatenated at runtime, e.g. '/api/' + name
		}
		if declaredRoute(path) {
			continue
		}
		unknown[path] = true
	}
	if len(unknown) > 0 {
		list := make([]string, 0, len(unknown))
		for path := range unknown {
			list = append(list, path)
		}
		sort.Strings(list)
		t.Fatalf("UI calls API paths missing from the route table: %v", list)
	}
}

// declaredRoute reports paths that are either read-only endpoints needing no
// rule or that match a rule other than the unmatched default.
func declaredRoute(path string) bool {
	switch path {
	case "/api", "/api/me", "/api/login", "/api/nodes", "/api/crypto/key":
		return true
	}
	rule, _, _ := lookupRoute(path)
	return rule != unmatchedRoute
}
