package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"jarpilot/internal/securefile"
)

type roleCapability struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Group is the heading the role editor lists the operation under.
	Group  string `json:"group,omitempty"`
	Method string `json:"-"`
	Path   string `json:"-"`
}

// roleVersion is the current layout of saved roles: 2 added the monitoring
// menu, 3 split "添加服务" into one operation per kind of service, 4 gave
// release records their own menu and rollback, and alerts their own
// acknowledgement.
const roleVersion = 4

// splitServiceAdd lists the operations that "service.add" covered before
// version 3; saved roles holding it keep all of them.
var splitServiceAdd = []string{"service.add.nacos", "service.add.cache", "service.add.storage", "service.add.container", "service.add.tomcat", "service.add.existing"}

// Before version 4, release records were read with "受管服务" and rolled back
// with "管理备份", and alerts were acknowledged with "启动、停止、重启服务";
// saved roles holding those keep what they could do.
var (
	splitReleaseMenu    = map[string]string{"services": "releases"}
	splitVersion4Action = map[string]string{"service.backup": "release.rollback", "service.control": "monitoring.ack"}
)

type roleDefinition struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Base        string   `json:"base"`
	MenuVersion int      `json:"menu_version,omitempty"`
	Menus       []string `json:"menus"`
	Actions     []string `json:"actions"`
	Builtin     bool     `json:"builtin"`
}

var roleMenuCatalog = []roleCapability{
	{ID: "dashboard", Label: "控制端概览"}, {ID: "machines", Label: "机器列表"}, {ID: "monitoring", Label: "监控"},
	{ID: "services", Label: "受管服务"}, {ID: "files", Label: "文件与备份"}, {ID: "releases", Label: "发布记录"},
	{ID: "database", Label: "数据库"}, {ID: "proxy", Label: "反向代理"},
	{ID: "jdk", Label: "JDK 管理"}, {ID: "logs", Label: "日志"},
	{ID: "accounts", Label: "账号管理"}, {ID: "operations", Label: "操作任务与审计"},
}

var roleActionCatalog = []roleCapability{
	{ID: "machine.add", Label: "添加机器与拨号", Group: "机器", Method: http.MethodPost, Path: "/api/dial"},
	{ID: "machine.remove", Label: "移除机器与拨号", Group: "机器", Method: http.MethodPost, Path: "/api/dial/remove"},
	{ID: "machine.group", Label: "机器分组与排序", Group: "机器", Method: http.MethodPost, Path: "/api/node-groups"},
	{ID: "machine.reboot", Label: "重启机器", Group: "机器", Method: http.MethodPost, Path: "/api/nodes/n/reboot"},
	{ID: "machine.env", Label: "修改机器环境变量", Group: "机器", Method: http.MethodPut, Path: "/api/nodes/n/machine-env"},
	{ID: "machine.time", Label: "同步时间与时区", Group: "机器", Method: http.MethodPost, Path: "/api/nodes/n/system-time"},
	{ID: "machine.terminal", Label: "执行终端命令", Group: "机器", Method: http.MethodPost, Path: "/api/nodes/n/terminal"},
	{ID: "machine.files", Label: "查看与管理机器文件", Group: "机器", Method: http.MethodPost, Path: "/api/nodes/n/machine-files"},
	{ID: "machine.web", Label: "代理机器本机网页", Group: "机器", Method: http.MethodPost, Path: "/api/nodes/n/web-proxy"},
	{ID: "agent.upgrade", Label: "升级 Agent", Group: "机器", Method: http.MethodPost, Path: "/api/nodes/n/agent"},
	{ID: "service.add", Label: "添加 JAR 服务", Group: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/services"},
	{ID: "service.add.nacos", Label: "部署 Nacos", Group: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/nacos"},
	{ID: "service.add.cache", Label: "部署缓存服务（Redis、达梦 CDM）", Group: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/binary-service"},
	{ID: "service.add.storage", Label: "部署文件服务（MinIO、RustFS）", Group: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/binary-service"},
	{ID: "service.add.container", Label: "部署容器", Group: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/containers"},
	{ID: "service.add.tomcat", Label: "添加 Tomcat", Group: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/tomcat"},
	{ID: "service.add.existing", Label: "登记或接管已有服务（JAR、进程、中间件）", Group: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/existing-service"},
	{ID: "service.edit", Label: "修改与删除服务", Group: "服务运维", Method: http.MethodPut, Path: "/api/nodes/n/services/app"},
	{ID: "service.control", Label: "启动、停止、重启服务", Group: "服务运维", Method: http.MethodPost, Path: "/api/nodes/n/services/app/start"},
	{ID: "service.jar", Label: "更新与回滚 JAR、容器镜像", Group: "服务运维", Method: http.MethodPost, Path: "/api/nodes/n/services/app/jar"},
	{ID: "service.file", Label: "上传与编辑文件", Group: "服务运维", Method: http.MethodPost, Path: "/api/nodes/n/services/app/file"},
	{ID: "service.backup", Label: "管理备份", Group: "服务运维", Method: http.MethodPost, Path: "/api/nodes/n/services/app/rollback"},
	{ID: "service.logs", Label: "清空日志", Group: "服务运维", Method: http.MethodPost, Path: "/api/nodes/n/services/app/logs/clear"},
	{ID: "service.console", Label: "打开中间件页面", Group: "服务运维", Method: http.MethodPost, Path: "/api/nodes/n/services/app/console"},
	{ID: "release.rollback", Label: "整批回退发布", Group: "发布与告警", Method: http.MethodPost, Path: "/api/releases/r/rollback"},
	{ID: "monitoring.ack", Label: "确认告警", Group: "发布与告警", Method: http.MethodPost, Path: "/api/events/ack"},
	{ID: "database.manage", Label: "管理数据库连接及数据", Group: "数据库", Method: http.MethodPost, Path: "/api/nodes/n/db"},
	{ID: "database.query", Label: "执行 SQL 命令", Group: "数据库", Method: http.MethodPost, Path: "/api/nodes/n/db/app/query"},
	{ID: "database.proxy", Label: "数据库端口代理", Group: "数据库", Method: http.MethodPost, Path: "/api/db-proxy"},
	{ID: "proxy.manage", Label: "管理反向代理", Group: "反向代理与 JDK", Method: http.MethodPost, Path: "/api/nodes/n/nginx"},
	{ID: "jdk.manage", Label: "安装与维护 JDK", Group: "反向代理与 JDK", Method: http.MethodPost, Path: "/api/nodes/n/jdks"},
	{ID: "accounts.manage", Label: "管理账号", Group: "账号与任务", Method: http.MethodPost, Path: "/api/users"},
	{ID: "operations.cancel", Label: "终止操作任务", Group: "账号与任务", Method: http.MethodPost, Path: "/api/operations/1/cancel"},
}

func defaultRoles() map[string]roleDefinition {
	out := make(map[string]roleDefinition)
	menuDefaults := map[string][]string{
		"manager":   {"dashboard", "machines", "monitoring", "services", "files", "releases", "database", "proxy", "jdk", "logs", "accounts", "operations"},
		"operator":  {"dashboard", "machines", "monitoring", "services", "files", "releases", "jdk", "logs"},
		"developer": {"dashboard", "machines", "monitoring", "services", "files", "releases", "database", "proxy", "jdk", "logs"},
		"viewer":    {"dashboard", "machines", "monitoring", "services", "files", "releases", "logs"},
	}
	for _, item := range []struct{ id, name string }{{"admin", "超级管理员"}, {"manager", "管理员"}, {"operator", "运维"}, {"developer", "开发"}, {"viewer", "只读"}} {
		role := roleDefinition{ID: item.id, Name: item.name, Base: item.id, Builtin: true, MenuVersion: roleVersion}
		if item.id == "admin" {
			for _, menu := range roleMenuCatalog {
				role.Menus = append(role.Menus, menu.ID)
			}
		} else {
			role.Menus = append(role.Menus, menuDefaults[item.id]...)
		}
		for _, action := range roleActionCatalog {
			if action.ID != "database.proxy" && roleMayMutate(item.id, action.Method, action.Path) || item.id == "admin" && action.ID == "database.proxy" {
				role.Actions = append(role.Actions, action.ID)
			}
		}
		out[item.id] = role
	}
	return out
}

func (s *accountStore) loadRoles() error {
	s.rolePath = filepath.Join(filepath.Dir(s.path), "roles.json")
	s.roles = defaultRoles()
	data, err := securefile.ReadFile(s.rolePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var records []roleDefinition
	if err := json.Unmarshal(data, &records); err != nil {
		return fmt.Errorf("解析角色文件失败: %w", err)
	}
	loaded := make(map[string]roleDefinition, len(records))
	for _, role := range records {
		role.Builtin = validAccountRole(role.ID)
		if role.MenuVersion < 2 {
			for _, menu := range role.Menus {
				if menu == "machines" {
					hasMonitoring := false
					for _, existing := range role.Menus {
						if existing == "monitoring" {
							hasMonitoring = true
							break
						}
					}
					if !hasMonitoring {
						role.Menus = append(role.Menus, "monitoring")
					}
					break
				}
			}
			role.MenuVersion = 2
		}
		if role.MenuVersion < 3 {
			role.Actions = migrateServiceAdd(role.Actions)
			role.MenuVersion = 3
		}
		if role.MenuVersion < 4 {
			role.Menus = migrateSplit(role.Menus, splitReleaseMenu)
			role.Actions = migrateSplit(role.Actions, splitVersion4Action)
			role.MenuVersion = 4
		}
		if _, exists := loaded[role.ID]; exists {
			return fmt.Errorf("角色文件包含重复角色 %s", role.ID)
		}
		if err := validateRoleDefinition(role); err != nil {
			return fmt.Errorf("角色文件无效: %w", err)
		}
		loaded[role.ID] = role
	}
	for _, id := range []string{"admin", "manager", "operator", "developer", "viewer"} {
		if _, ok := loaded[id]; !ok {
			loaded[id] = s.roles[id]
		}
	}
	loaded["admin"] = s.roles["admin"]
	s.roles = loaded
	return nil
}

func migrateServiceAdd(actions []string) []string {
	has := make(map[string]bool, len(actions))
	for _, id := range actions {
		has[id] = true
	}
	if !has["service.add"] {
		return actions
	}
	for _, id := range splitServiceAdd {
		if !has[id] {
			actions = append(actions, id)
		}
	}
	return actions
}

// migrateSplit adds, for each held permission that was split, the one taken
// out of it.
func migrateSplit(held []string, split map[string]string) []string {
	has := make(map[string]bool, len(held))
	for _, id := range held {
		has[id] = true
	}
	out := held
	for _, id := range held {
		if added, ok := split[id]; ok && !has[added] {
			out = append(out, added)
			has[added] = true
		}
	}
	return out
}

func validateRoleDefinition(role roleDefinition) error {
	if !validAccountName(role.ID) || utf8.RuneCountInString(strings.TrimSpace(role.Name)) < 1 || utf8.RuneCountInString(role.Name) > 40 {
		return fmt.Errorf("角色标识或名称无效")
	}
	if !validAccountRole(role.Base) || (role.ID != "admin" && role.Base == "admin") {
		return fmt.Errorf("角色权限模板无效")
	}
	if validAccountRole(role.ID) && role.Base != role.ID {
		return fmt.Errorf("内置角色权限模板不可变")
	}
	knownMenus := make(map[string]bool, len(roleMenuCatalog))
	for _, item := range roleMenuCatalog {
		knownMenus[item.ID] = true
	}
	seen := make(map[string]bool)
	for _, id := range role.Menus {
		if !knownMenus[id] || seen[id] {
			return fmt.Errorf("未知或重复的菜单权限 %s", id)
		}
		seen[id] = true
	}
	knownActions := make(map[string]roleCapability, len(roleActionCatalog))
	for _, item := range roleActionCatalog {
		knownActions[item.ID] = item
	}
	seen = make(map[string]bool)
	for _, id := range role.Actions {
		_, ok := knownActions[id]
		if !ok || seen[id] {
			return fmt.Errorf("角色不能使用操作权限 %s", id)
		}
		seen[id] = true
	}
	return nil
}

func (s *accountStore) listRoles() []roleDefinition {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]roleDefinition, 0, len(s.roles))
	for _, role := range s.roles {
		out = append(out, role)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *accountStore) baseRole(roleID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if role, ok := s.roles[roleID]; ok {
		return role.Base
	}
	return ""
}

func (s *accountStore) rolePermissions(roleID string) (roleDefinition, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	role, ok := s.roles[roleID]
	return role, ok
}

func (s *accountStore) validRoleLocked(roleID string) bool { _, ok := s.roles[roleID]; return ok }

func (s *accountStore) saveRolesLocked(roles map[string]roleDefinition) error {
	list := make([]roleDefinition, 0, len(roles))
	for _, role := range roles {
		list = append(list, role)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return securefile.WriteFile(s.rolePath, append(data, '\n'))
}

func (s *accountStore) saveRole(role roleDefinition) error {
	if role.ID == "admin" {
		return fmt.Errorf("超级管理员角色不可修改")
	}
	role.Builtin = validAccountRole(role.ID)
	role.MenuVersion = roleVersion
	if err := validateRoleDefinition(role); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.roles) >= 128 && !s.validRoleLocked(role.ID) {
		return fmt.Errorf("最多创建 128 个角色")
	}
	next := make(map[string]roleDefinition, len(s.roles)+1)
	for id, existing := range s.roles {
		next[id] = existing
	}
	next[role.ID] = role
	if err := s.saveRolesLocked(next); err != nil {
		return err
	}
	s.roles = next
	return nil
}

func (s *accountStore) deleteRole(roleID string) error {
	if validAccountRole(roleID) {
		return fmt.Errorf("内置角色不可删除")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validRoleLocked(roleID) {
		return fmt.Errorf("角色不存在")
	}
	for _, user := range s.users {
		if user.Role == roleID {
			return fmt.Errorf("角色已绑定账号，请先调整账号角色")
		}
	}
	next := make(map[string]roleDefinition, len(s.roles)-1)
	for id, role := range s.roles {
		if id != roleID {
			next[id] = role
		}
	}
	if err := s.saveRolesLocked(next); err != nil {
		return err
	}
	s.roles = next
	return nil
}

func (s *accountStore) actionAllowed(roleID, method, path string) bool {
	if routeOpenToAll(method, path) {
		return true // handler only permits cancelling the caller's own upload
	}
	if roleID == "admin" {
		return true
	}
	role, ok := s.rolePermissions(roleID)
	if !ok {
		return false
	}
	id := roleActionForRoute(method, path)
	if id == "" {
		return validAccountRole(roleID)
	}
	for _, action := range role.Actions {
		if routeActionIncludes(id, action) {
			return true
		}
	}
	return false
}

// routeActionIncludes reports whether a route's action ("a" or "a|b") is
// satisfied by the operation id.
func routeActionIncludes(route, id string) bool {
	for _, want := range strings.Split(route, "|") {
		if want == id {
			return true
		}
	}
	return false
}

// roleHasAction reports whether a role holds one operation; admin holds all.
func (s *accountStore) roleHasAction(roleID, id string) bool {
	if roleID == "admin" {
		return true
	}
	role, ok := s.rolePermissions(roleID)
	if !ok {
		return false
	}
	for _, action := range role.Actions {
		if action == id {
			return true
		}
	}
	return false
}

// A selected operation can be granted above its initial preset. Manager is the
// maximum for configurable roles; only the fixed admin role can use admin-only APIs.
func (s *accountStore) effectiveRole(roleID, base, method, path string) string {
	if base == "admin" || roleID == "admin" || roleID == "" {
		return base
	}
	role, ok := s.rolePermissions(roleID)
	if !ok {
		return base
	}
	if safeMethod(method) {
		menu := roleMenuForRoute(path)
		if menu != "" && s.menuAllowed(roleID, menu) {
			needed := map[string][]string{
				"accounts":   {"accounts.manage"},
				"operations": {"operations.cancel"},
				"database":   {"database.manage", "database.query", "database.proxy"},
				"proxy":      {"proxy.manage"},
				"jdk":        {"jdk.manage"},
				"files":      {"service.file", "service.backup"},
			}
			for _, required := range needed[menu] {
				for _, granted := range role.Actions {
					if granted == required {
						return "manager"
					}
				}
			}
		}
		// Reading a feature follows the right to change it: a role given an
		// operation beyond its base reads that feature (the disks, the machine
		// environment, the files to download…) as it may change it, instead of
		// being turned away when the page first loads what it shows.
		if menu != "" && !s.menuAllowed(roleID, menu) {
			return base
		}
		if id := roleActionForRoute(method, path); id != "" && !lookupRouteAdminOnly(path) && grantedBeyondBase(role, id) {
			return "manager"
		}
		return base
	}
	if roleMayMutate(base, method, path) {
		return base
	}
	id := roleActionForRoute(method, path)
	if id == "" || !roleMayMutate("manager", method, path) {
		return base
	}
	if grantedBeyondBase(role, id) {
		return "manager"
	}
	return base
}

// grantedBeyondBase reports a route's operation that the role holds although
// its base role's preset does not. Existing roles keep their old route
// boundaries until an operation outside their default preset is explicitly
// selected by the administrator.
func grantedBeyondBase(role roleDefinition, id string) bool {
	for _, item := range defaultRoles()[role.Base].Actions {
		if routeActionIncludes(id, item) {
			return false
		}
	}
	for _, item := range role.Actions {
		if routeActionIncludes(id, item) {
			return true
		}
	}
	return false
}

func lookupRouteAdminOnly(path string) bool {
	rule, _, _ := lookupRoute(path)
	return rule.adminOnly
}

func (s *accountStore) menuAllowed(roleID, menu string) bool {
	if roleID == "admin" {
		return true
	}
	role, ok := s.rolePermissions(roleID)
	if !ok {
		return false
	}
	for _, id := range role.Menus {
		if id == menu {
			return true
		}
	}
	return false
}
