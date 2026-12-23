package server

import (
	"net/http"
	"strings"
)

// routeRule declares, in one place, how an API path is authorized. Adding an
// endpoint means adding (or extending) a rule here; the menu check, operation
// permission, built-in role allowlists and upload body limit all derive from it.
//
// Rules are ordered and the first match wins. A rule matches by exactly one of:
//   - path:   the raw request path, exactly;
//   - prefix: the raw request path prefix;
//   - node:   segments after /api/nodes/{id}/, where "*" matches any one
//     segment (even empty), "+" a non-empty segment and a trailing "**" any
//     remaining segments (including none). "" is the node itself.
type routeRule struct {
	path, prefix, node string

	// action is the configurable operation permission required to mutate;
	// "a|b" accepts either.
	action string
	// menu must be granted to read (GET/HEAD/OPTIONS) the route.
	menu string
	// upload marks POST bodies that stream up to maxUploadSize.
	upload bool
	// adminOnly denies mutation even to managers.
	adminOnly bool
	// openToAll lets every signed-in account POST (endpoints acting on the
	// caller's own session or uploads).
	openToAll bool
	// mutators lists, per method, the built-in roles below manager allowed to
	// mutate by default. Admin and manager may mutate unless adminOnly.
	mutators map[string][]string

	segments []string
}

const (
	roleOperator  = "operator"
	roleDeveloper = "developer"
	roleViewer    = "viewer"
)

type methodRoles map[string][]string

func post(roles ...string) methodRoles { return methodRoles{http.MethodPost: roles} }
func put(roles ...string) methodRoles  { return methodRoles{http.MethodPut: roles} }
func del(roles ...string) methodRoles  { return methodRoles{http.MethodDelete: roles} }

// writes grants POST, PUT and DELETE.
func writes(roles ...string) methodRoles {
	return methodRoles{http.MethodPost: roles, http.MethodPut: roles, http.MethodDelete: roles}
}

func allow(sets ...methodRoles) map[string][]string {
	out := map[string][]string{}
	for _, set := range sets {
		for method, roles := range set {
			out[method] = append(out[method], roles...)
		}
	}
	return out
}

// serviceRoutes covers /api/nodes/{id}/services/... . Operators may change
// anything under services; developers get an explicit list.
func serviceRoutes() []routeRule {
	opAll := writes(roleOperator)
	rules := []routeRule{
		{node: "services", action: "service.add", mutators: allow(opAll, post(roleDeveloper))},
		{node: "services/+", action: "service.edit", mutators: allow(opAll, put(roleDeveloper))},
		{node: "services/*", action: "service.edit", mutators: allow(opAll)},
	}
	devPost := func(pattern, action, menu string, upload bool) routeRule {
		return routeRule{node: pattern, action: action, menu: menu, upload: upload, mutators: allow(opAll, post(roleDeveloper))}
	}
	opOnly := func(pattern, action, menu string, upload bool) routeRule {
		return routeRule{node: pattern, action: action, menu: menu, upload: upload, mutators: allow(opAll)}
	}
	for _, control := range []string{"start", "stop", "restart"} {
		rules = append(rules, devPost("services/+/"+control, "service.control", "", false))
	}
	rules = append(rules,
		opOnly("services/*/start/**", "service.control", "", false),
		opOnly("services/*/stop/**", "service.control", "", false),
		opOnly("services/*/restart/**", "service.control", "", false),

		devPost("services/+/jar", "service.jar", "", true),
		opOnly("services/*/jar", "service.jar", "", true),
		opOnly("services/*/jar/**", "service.jar", "", false),

		// Changing the image is to a container what a new JAR is to a JAR service.
		devPost("services/+/container", "service.jar", "", true),

		devPost("services/+/file", "service.file", "", true),
		opOnly("services/*/file", "service.file", "", true),
		opOnly("services/*/file/**", "service.file", "", false),

		// Rolling a JAR back belongs to "更新与回滚 JAR" as well as to managing backups.
		devPost("services/+/rollback", "service.jar|service.backup", "", false),
		opOnly("services/*/rollback/**", "service.jar|service.backup", "", false),

		devPost("services/+/backups/note", "service.backup", "files", false),
		devPost("services/+/backups/delete", "service.backup", "files", false),
		opOnly("services/*/backups/**", "service.backup", "files", false),

		devPost("services/+/logs/clear", "service.logs", "logs", false),
		opOnly("services/*/logs/**", "service.logs", "logs", false),

		devPost("services/+/console", "service.console", "", false),
		opOnly("services/*/console/**", "service.console", "", false),

		// The page backs a front-end directory up before uploading into it.
		devPost("services/+/webdir/backup", "service.file|service.backup", "files", false),
		devPost("services/+/webdir/rollback", "service.backup", "files", false),
		devPost("services/+/webdir/rename", "service.file", "files", false),
		devPost("services/+/webdir/backups/note", "service.backup", "files", false),
		devPost("services/+/webdir/backups/delete", "service.backup", "files", false),
		opOnly("services/*/webdir/backup/**", "service.backup", "files", false),
		opOnly("services/*/webdir/rollback/**", "service.backup", "files", false),
		opOnly("services/*/webdir/backups/**", "service.backup", "files", false),
		opOnly("services/*/webdir/**", "service.file", "files", false),
	)
	for _, fileOp := range []string{"read", "write", "mkdir", "rename", "move", "delete"} {
		rules = append(rules, devPost("services/+/files/"+fileOp, "service.file", "files", false))
	}
	rules = append(rules,
		opOnly("services/*/files/**", "service.file", "files", false),

		devPost("services/+/remote-web", "service.file", "", false),
		routeRule{node: "services/*/remote-web/*", action: "service.file", mutators: allow(opAll, del(roleDeveloper))},
		opOnly("services/*/remote-web/**", "service.file", "", false),

		// The datasource is a file of the service, password included.
		devPost("services/+/nacos/database", "service.file", "files", false),
		devPost("services/+/nacos", "service.edit", "", false),
		opOnly("services/*/nacos/**", "service.edit", "", false),

		opOnly("services/**", "", "", false),
	)
	return rules
}

func buildRouteTable() []routeRule {
	rules := []routeRule{
		{path: "/api/db-proxy", action: "database.proxy", menu: "database"},
		// Signing out and changing one's own password act on the caller only:
		// every signed-in account may, custom roles included.
		{path: "/api/logout", openToAll: true, mutators: allow(post(roleViewer, roleOperator, roleDeveloper))},
		{path: "/api/users/password", menu: "accounts", openToAll: true, mutators: allow(post(roleViewer, roleOperator, roleDeveloper))},
		{path: "/api/operations/mine/cancel", menu: "operations", openToAll: true},
		{path: "/api/operations/mine/pause", menu: "operations", openToAll: true},
		{prefix: "/api/users", action: "accounts.manage", menu: "accounts"},
		{path: "/api/operations/mine", action: "operations.cancel"},
		{prefix: "/api/operations/", action: "operations.cancel", menu: "operations"},
		{path: "/api/dial", action: "machine.add", menu: "machines", mutators: allow(post(roleOperator, roleDeveloper))},
		{path: "/api/dial/cert", action: "machine.add", mutators: allow(post(roleOperator, roleDeveloper))},
		{path: "/api/dial/reconnect", action: "machine.add", mutators: allow(post(roleOperator, roleDeveloper))},
		{path: "/api/dial/remove", action: "machine.remove", mutators: allow(post(roleOperator))},
		// Editing an address can disconnect its machine, as removing it does.
		{path: "/api/dial/edit", action: "machine.remove", mutators: allow(post(roleOperator))},
		{path: "/api/dial/reboot", action: "machine.reboot"},
		{path: "/api/dial/legacy", action: "machine.remove", adminOnly: true},
		{prefix: "/api/dial/", action: "machine.remove"},
		{prefix: "/api/node-groups", action: "machine.group"},
		// The stored child account acts on every machine of the child.
		{prefix: "/api/mcp", adminOnly: true},
		{path: "/api/children/upgrade", adminOnly: true, upload: true},
		{prefix: "/api/children", adminOnly: true},
		{path: "/api/agents/upgrade", action: "agent.upgrade", upload: true},
		{prefix: "/api/roles", menu: "accounts"},
		{path: "/api/audit/clear", menu: "operations", adminOnly: true},
		{prefix: "/api/audit", menu: "operations"},
		{prefix: "/api/operations", menu: "operations"},
		// The same readings as /api/nodes/{id}/sysinfo, of every visible machine.
		{path: "/api/machines/sysinfo", menu: "monitoring"},
		{path: "/api/events", menu: "monitoring"},
		{path: "/api/events/ack", action: "monitoring.ack", menu: "monitoring", mutators: allow(post(roleOperator, roleDeveloper))},
		{path: "/api/releases", menu: "releases"},
		{prefix: "/api/releases/", action: "release.rollback", menu: "releases", mutators: allow(post(roleOperator, roleDeveloper))},
		{path: "/api/server/upgrade", upload: true, adminOnly: true},
		{prefix: "/api/server/logs", menu: "logs", adminOnly: true},
		// The page sends the backup in chunks, as it sends every other file.
		{path: "/api/server/restore", upload: true, adminOnly: true},
		{prefix: "/api/server/", adminOnly: true},

		{node: "", action: "machine.remove", mutators: allow(del(roleOperator))},
		{node: "reboot/**", action: "machine.reboot"},
		{node: "machine-env", action: "machine.env", mutators: allow(put(roleOperator))},
		{node: "machine-env/**", action: "machine.env"},
		{node: "system-time/**", action: "machine.time"},
		{node: "terminal/**", action: "machine.terminal"},
		// Formatting and mounting is as powerful as a root command.
		{node: "disks/**", action: "machine.terminal"},
		// Reading is limited to the super administrator by the handler as well.
		{node: "resource-tune/**", adminOnly: true},
		{node: "system-packages/preflight", action: "machine.terminal", upload: true},
		{node: "system-packages/**", action: "machine.terminal"},
		{node: "machine-files/upload", action: "machine.files", upload: true},
		{node: "machine-files/**", action: "machine.files"},
		{node: "web-proxy/**", action: "machine.web"},
		{node: "agent", action: "agent.upgrade", upload: true},
		{node: "agent/**", action: "agent.upgrade"},
		{node: "group/**", action: "machine.group"},
		// Naming a machine belongs to adding it: whoever may add machines may label them.
		{node: "label", action: "machine.add", mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "label/**", action: "machine.add"},
		{node: "nginx/upload", action: "proxy.manage", menu: "proxy", upload: true, mutators: allow(writes(roleDeveloper))},
		{node: "nginx/**", action: "proxy.manage", menu: "proxy", mutators: allow(writes(roleDeveloper))},
		{node: "db", action: "database.manage", menu: "database", mutators: allow(post(roleDeveloper))},
		{node: "db/*/query", action: "database.query", menu: "database", mutators: allow(post(roleDeveloper))},
		{node: "db/*/query/**", action: "database.query", menu: "database"},
		{node: "db/*/data", action: "database.manage", menu: "database", mutators: allow(post(roleDeveloper))},
		{node: "db/*/rename", action: "database.manage", menu: "database", mutators: allow(post(roleDeveloper))},
		{node: "db/**", action: "database.manage", menu: "database"},
		{node: "jdks", action: "jdk.manage", menu: "jdk", upload: true},
		{node: "jdks/+/certs", action: "jdk.manage", menu: "jdk", upload: true},
		{node: "jdks/**", action: "jdk.manage", menu: "jdk"},
		{node: "agentlog/**", action: "service.logs", menu: "logs"},
		// The preflight only inspects a JAR; adding or registering a JAR service runs it too.
		{node: "jar-preflight", action: "service.jar|service.add|service.add.existing", mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "jar-preflight/**", action: "service.jar|service.add|service.add.existing"},
		{node: "tomcat", action: "service.add.tomcat", mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "tomcat/install", action: "service.add.tomcat", upload: true, mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "tomcat/**", action: "service.add.tomcat"},
		{node: "nacos", action: "service.add.nacos", upload: true, mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "nacos/database", action: "service.add.nacos", mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "nacos/**", action: "service.add.nacos"},
		// The handler checks which of the two the requested kind needs.
		{node: "binary-service", action: binaryServiceActions, upload: true, mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "binary-service/**", action: binaryServiceActions},
		{node: "containers", action: "service.add.container", upload: true, mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "existing-service", action: "service.add.existing", mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "existing-service/inspect", action: "service.add.existing", mutators: allow(post(roleOperator, roleDeveloper))},
		{node: "existing-service/**", action: "service.add.existing"},
		{node: "sysinfo/**", menu: "monitoring"},
		{node: "metrics/**", menu: "monitoring"},
		// Exporting service definitions shows what GET services/{name} shows.
		{node: "export/**"},
	}
	rules = append(rules, serviceRoutes()...)
	for i := range rules {
		if rules[i].path == "" && rules[i].prefix == "" && rules[i].node != "" {
			rules[i].segments = strings.Split(rules[i].node, "/")
		}
	}
	return rules
}

var routeTable = buildRouteTable()

// Paths that match no rule get no permissions beyond admin/manager defaults.
var unmatchedRoute = &routeRule{}

func matchSegments(pattern, parts []string) bool {
	for i, want := range pattern {
		if want == "**" && i == len(pattern)-1 {
			return true
		}
		if i >= len(parts) {
			return false
		}
		switch want {
		case "*":
		case "+":
			if parts[i] == "" {
				return false
			}
		default:
			if parts[i] != want {
				return false
			}
		}
	}
	return len(pattern) == len(parts)
}

// lookupRoute returns the governing rule and, for /api/nodes/ paths, the node
// ID (possibly empty) with isNode=true.
func lookupRoute(path string) (rule *routeRule, nodeID string, isNode bool) {
	var rest []string
	if strings.HasPrefix(path, "/api/nodes/") {
		parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/nodes/"), "/"), "/")
		nodeID, rest, isNode = parts[0], parts[1:], true
	}
	for i := range routeTable {
		candidate := &routeTable[i]
		switch {
		case candidate.path != "":
			if path == candidate.path {
				return candidate, nodeID, isNode
			}
		case candidate.prefix != "":
			if strings.HasPrefix(path, candidate.prefix) {
				return candidate, nodeID, isNode
			}
		case isNode:
			if matchSegments(candidate.segments, rest) {
				return candidate, nodeID, isNode
			}
		}
	}
	return unmatchedRoute, nodeID, isNode
}

// binaryServiceActions: Redis/CDM and MinIO/RustFS share one endpoint.
const binaryServiceActions = "service.add.cache|service.add.storage"

func roleActionForRoute(_, path string) string {
	rule, _, _ := lookupRoute(path)
	return rule.action
}

func roleMenuForRoute(path string) string {
	rule, _, _ := lookupRoute(path)
	return rule.menu
}

func uploadRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	rule, nodeID, isNode := lookupRoute(r.URL.Path)
	return rule.upload && (!isNode || nodeID != "")
}

// routeOpenToAll reports endpoints any signed-in account may POST to.
func routeOpenToAll(method, path string) bool {
	rule, _, _ := lookupRoute(path)
	return method == http.MethodPost && rule.openToAll
}

// roleMayMutate applies a built-in role's default write boundary. Custom roles
// are checked with their base role plus their selected operations.
func roleMayMutate(role, method, path string) bool {
	rule, nodeID, isNode := lookupRoute(path)
	if method == http.MethodPost && rule.openToAll {
		return role != ""
	}
	switch role {
	case "admin":
		return true
	case "manager":
		return !rule.adminOnly
	}
	if isNode && nodeID == "" {
		return false
	}
	for _, allowed := range rule.mutators[method] {
		if allowed == role {
			return true
		}
	}
	return false
}
