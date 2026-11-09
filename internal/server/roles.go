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
	ID     string `json:"id"`
	Label  string `json:"label"`
	Method string `json:"-"`
	Path   string `json:"-"`
}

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
	{ID: "services", Label: "受管服务"}, {ID: "files", Label: "文件与备份"},
	{ID: "database", Label: "数据库"}, {ID: "proxy", Label: "反向代理"},
	{ID: "jdk", Label: "JDK 管理"}, {ID: "logs", Label: "日志"},
	{ID: "accounts", Label: "账号管理"}, {ID: "operations", Label: "操作任务与审计"},
}

var roleActionCatalog = []roleCapability{
	{ID: "machine.add", Label: "添加机器与拨号", Method: http.MethodPost, Path: "/api/dial"},
	{ID: "machine.remove", Label: "移除机器与拨号", Method: http.MethodPost, Path: "/api/dial/remove"},
	{ID: "machine.group", Label: "机器分组与排序", Method: http.MethodPost, Path: "/api/node-groups"},
	{ID: "machine.reboot", Label: "重启机器", Method: http.MethodPost, Path: "/api/nodes/n/reboot"},
	{ID: "machine.env", Label: "修改机器环境变量", Method: http.MethodPut, Path: "/api/nodes/n/machine-env"},
	{ID: "machine.time", Label: "同步时间与时区", Method: http.MethodPost, Path: "/api/nodes/n/system-time"},
	{ID: "machine.terminal", Label: "执行终端命令", Method: http.MethodPost, Path: "/api/nodes/n/terminal"},
	{ID: "agent.upgrade", Label: "升级 Agent", Method: http.MethodPost, Path: "/api/nodes/n/agent"},
	{ID: "service.add", Label: "添加服务", Method: http.MethodPost, Path: "/api/nodes/n/services"},
	{ID: "service.edit", Label: "修改与删除服务", Method: http.MethodPut, Path: "/api/nodes/n/services/app"},
	{ID: "service.control", Label: "启动、停止、重启服务", Method: http.MethodPost, Path: "/api/nodes/n/services/app/start"},
	{ID: "service.jar", Label: "更新与回滚 JAR", Method: http.MethodPost, Path: "/api/nodes/n/services/app/jar"},
	{ID: "service.file", Label: "上传与编辑文件", Method: http.MethodPost, Path: "/api/nodes/n/services/app/file"},
	{ID: "service.backup", Label: "管理备份", Method: http.MethodPost, Path: "/api/nodes/n/services/app/rollback"},
	{ID: "service.logs", Label: "清空日志", Method: http.MethodPost, Path: "/api/nodes/n/services/app/logs/clear"},
	{ID: "service.console", Label: "打开中间件页面", Method: http.MethodPost, Path: "/api/nodes/n/services/app/console"},
	{ID: "database.manage", Label: "管理数据库连接及数据", Method: http.MethodPost, Path: "/api/nodes/n/db"},
	{ID: "database.query", Label: "执行 SQL 命令", Method: http.MethodPost, Path: "/api/nodes/n/db/app/query"},
	{ID: "database.proxy", Label: "数据库端口代理", Method: http.MethodPost, Path: "/api/db-proxy"},
	{ID: "proxy.manage", Label: "管理反向代理", Method: http.MethodPost, Path: "/api/nodes/n/nginx"},
	{ID: "jdk.manage", Label: "安装与维护 JDK", Method: http.MethodPost, Path: "/api/nodes/n/jdks"},
	{ID: "accounts.manage", Label: "管理账号", Method: http.MethodPost, Path: "/api/users"},
	{ID: "operations.cancel", Label: "终止操作任务", Method: http.MethodPost, Path: "/api/operations/1/cancel"},
}

func defaultRoles() map[string]roleDefinition {
	out := make(map[string]roleDefinition)
	menuDefaults := map[string][]string{
		"manager":   {"dashboard", "machines", "monitoring", "services", "files", "database", "proxy", "jdk", "logs", "accounts", "operations"},
		"operator":  {"dashboard", "machines", "monitoring", "services", "files", "jdk", "logs"},
		"developer": {"dashboard", "machines", "monitoring", "services", "files", "database", "proxy", "jdk", "logs"},
		"viewer":    {"dashboard", "machines", "monitoring", "services", "files", "logs"},
	}
	for _, item := range []struct{ id, name string }{{"admin", "超级管理员"}, {"manager", "管理员"}, {"operator", "运维"}, {"developer", "开发"}, {"viewer", "只读"}} {
		role := roleDefinition{ID: item.id, Name: item.name, Base: item.id, Builtin: true, MenuVersion: 2}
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
	role.MenuVersion = 2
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

func roleActionForRoute(method, path string) string {
	if path == "/api/db-proxy" {
		return "database.proxy"
	}
	if path == "/api/logout" || path == "/api/users/password" {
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
	case "tomcat", "nacos", "binary-service", "existing-service":
		return "service.add"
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

func roleMenuForRoute(path string) string {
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

func (s *accountStore) actionAllowed(roleID, method, path string) bool {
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
		if menu == "" || !s.menuAllowed(roleID, menu) {
			return base
		}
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
		return base
	}
	if roleMayMutate(base, method, path) {
		return base
	}
	id := roleActionForRoute(method, path)
	if id == "" || !roleMayMutate("manager", method, path) {
		return base
	}
	// Existing roles keep their old route boundaries until an operation outside
	// their default preset is explicitly selected by the administrator.
	defaults := defaultRoles()[role.Base]
	for _, item := range defaults.Actions {
		if item == id {
			return base
		}
	}
	for _, item := range role.Actions {
		if item == id {
			return "manager"
		}
	}
	return base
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
