package server

import (
	"math/rand"
	"net/http"
	"strings"
	"testing"
)

func nodeRouteKey(route *nodeRoute) string {
	if route == nil {
		return ""
	}
	return route.pattern + "|" + route.method
}

// The dispatch table must pick, for every method and path, the handler the
// former condition chain picked, including empty node IDs and service names.
func TestNodeRouteTableMatchesLegacyDispatch(t *testing.T) {
	methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead}
	var paths []string
	for _, path := range routeSamplePaths() {
		if strings.HasPrefix(path, "/api/nodes/") {
			paths = append(paths, path)
		}
	}
	vocab := []string{"", "n", "app", "x", "services", "web-proxy", "close", "metrics", "terminal", "machine-files", "download",
		"download-folder", "upload", "system-time", "machine-env", "remote-web", "nacos", "console", "group", "label", "reboot",
		"cancel", "sysinfo", "nginx", "existing-service", "db", "tomcat", "binary-service", "jdks", "agent", "jar-preflight",
		"agentlog", "export", "clear", "logs", "start", "stop", "restart", "jar", "file", "files", "backups", "delete", "note",
		"webdir", "rollback", "backup", "rename", "read", "mkdir", "move", "write", "remove-plan", "disks", "dirs", "mount", "system-packages", "preflight", "database", "output", "containers", "container", "install", "resource-tune"}
	// Endpoints added since: the former chain answered 404.
	added := map[string]bool{"services/*/remove-plan|GET": true, "disks|GET": true, "disks/dirs|POST": true, "disks/mount|POST": true,
		"system-packages|GET": true, "system-packages/preflight|POST": true, "system-packages/install|POST": true, "system-packages/output|GET": true, "system-packages/cancel|POST": true,
		"services/+/nacos/database|": true, "nacos/database|": true,
		"terminal/start|POST": true, "terminal/output/+|GET": true, "terminal/stop/+|POST": true,
		"containers|GET": true, "containers|POST": true, "services/+/container|POST": true,
		"tomcat/install|POST": true, "resource-tune|GET": true, "resource-tune|POST": true}
	rng := rand.New(rand.NewSource(63))
	for i := 0; i < 300000; i++ {
		segments := make([]string, 1+rng.Intn(7))
		for j := range segments {
			segments[j] = vocab[rng.Intn(len(vocab))]
		}
		if rng.Intn(4) > 0 {
			segments[0] = "n"
		}
		if rng.Intn(3) > 0 && len(segments) > 1 {
			segments[1] = "services"
		}
		paths = append(paths, "/api/nodes/"+strings.Join(segments, "/"))
	}
	hit := map[string]bool{}
	failures := 0
	for _, path := range paths {
		parts := nodeRouteParts(path)
		for _, method := range methods {
			want := legacyNodeRoute(method, parts)
			got := nodeRouteKey(lookupNodeRoute(method, parts))
			hit[got] = true
			if added[got] && want == "" {
				continue
			}
			if got != want {
				failures++
				if failures <= 20 {
					t.Errorf("%s %s: table %q, legacy %q", method, path, got, want)
				}
			}
		}
	}
	if failures > 0 {
		t.Fatalf("%d mismatches", failures)
	}
	for i := range nodeRouteTable {
		if key := nodeRouteKey(&nodeRouteTable[i]); !hit[key] {
			t.Errorf("route %q is never reached", key)
		}
	}
}

// Every dispatched node endpoint must also be governed by a permission rule,
// so a new handler cannot silently fall back to admin/manager-only defaults.
func TestNodeRoutesHavePermissionRules(t *testing.T) {
	for _, route := range nodeRouteTable {
		path := "/api/nodes/n"
		if route.pattern != "" {
			path += "/" + strings.NewReplacer("/**", "/x", "+", "app", "*", "app").Replace(route.pattern)
		}
		if rule, _, _ := lookupRoute(path); rule == unmatchedRoute {
			t.Errorf("%s %s has no permission rule", route.method, path)
		}
	}
}
