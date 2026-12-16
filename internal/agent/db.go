package agent

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

// DBManager 管理本节点配置的数据库连接（类型见 dbTypes，可多条）
type DBManager struct {
	mu    sync.Mutex
	path  string
	conns map[string]proto.DBConn
	data  *dbDataState
}

func NewDBManager(dataDir string) *DBManager {
	m := &DBManager{
		path:  filepath.Join(dataDir, "dbconns.yaml"),
		conns: map[string]proto.DBConn{},
	}
	m.load()
	return m
}

func (m *DBManager) load() {
	data, err := securefile.ReadFile(m.path)
	if err != nil {
		return
	}
	var list []proto.DBConn
	if yaml.Unmarshal(data, &list) != nil {
		return
	}
	for _, c := range list {
		m.conns[c.Name] = c
	}
}

func (m *DBManager) saveLocked() error {
	return m.saveConnsLocked(m.conns)
}

func (m *DBManager) saveConnsLocked(conns map[string]proto.DBConn) error {
	list := make([]proto.DBConn, 0, len(conns))
	for _, c := range conns {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	data, err := yaml.Marshal(list)
	if err != nil {
		return err
	}
	return writeDBConfigAtomic(m.path, data)
}

func validateDBConn(c proto.DBConn) error {
	if strings.TrimSpace(c.Name) == "" || len(c.Name) > 128 || strings.ContainsAny(c.Name, "/\\") || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 {
		return fmt.Errorf("连接名不能为空、不能含斜杠或控制字符且不能超过 128 字节")
	}
	if !validDBType(c.Type) {
		return fmt.Errorf("未知数据库类型 %q（%s）", c.Type, strings.Join(dbTypes, "/"))
	}
	if c.Type == "sqlite" {
		if c.Port < 0 || c.Port > 65535 {
			return fmt.Errorf("端口须为 0 至 65535")
		}
		return validateSQLitePath(c.DBName)
	}
	if strings.TrimSpace(c.Host) == "" || c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("主机必填，端口须为 1 至 65535")
	}
	return nil
}

// List 返回全部连接（去掉密码）
func (m *DBManager) List() []proto.DBConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]proto.DBConn, 0, len(m.conns))
	for _, c := range m.conns {
		c.Password = ""
		c.Revision, _ = m.dbRevisionLocked(c.Name)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *DBManager) get(name string) (proto.DBConn, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.conns[name]
	return c, ok
}

// Set 新增或更新；密码为空时保留原密码（便于改配置不重填密码）
func (m *DBManager) Set(c proto.DBConn) error {
	if err := validateDBConn(c); err != nil {
		return err
	}
	if c.Type == "sqlite" {
		if err := m.validateSQLiteTarget(c.DBName); err != nil {
			return err
		}
	}
	unlock := m.lockDBData(c.Name)
	defer unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.CreateOnly {
		if _, exists := m.conns[c.Name]; exists {
			return fmt.Errorf("数据库连接 %q 已存在，请改用编辑", c.Name)
		}
	}
	if c.Revision != "" {
		current, err := m.dbRevisionLocked(c.Name)
		if _, exists := m.conns[c.Name]; !exists || err != nil || current != c.Revision {
			return fmt.Errorf("数据库连接已变化，请刷新后重新编辑")
		}
	}
	// 未显式设置密码且留空 → 保留原密码（改配置不必重填）；显式设置则按填的来（空=清空）
	if !c.PasswordSet && c.Password == "" {
		if old, ok := m.conns[c.Name]; ok {
			c.Password = old.Password
		}
	}
	c.PasswordSet = false // 不持久化该标记
	c.Revision, c.CreateOnly = "", false
	candidate := make(map[string]proto.DBConn, len(m.conns)+1)
	for name, existing := range m.conns {
		candidate[name] = existing
	}
	candidate[c.Name] = c
	if err := m.saveConnsLocked(candidate); err != nil {
		return err
	}
	m.conns = candidate
	m.invalidateDBDataLocked(c.Name)
	return nil
}

// Rename updates the key and configuration in one durable write. Both names
// are locked so concurrent queries or edits cannot race the migration.
func (m *DBManager) Rename(oldName string, c proto.DBConn) error {
	if oldName == "" || oldName == c.Name || c.Revision == "" {
		return fmt.Errorf("改名需要原连接名和最新版本，请刷新后重试")
	}
	if err := validateDBConn(c); err != nil {
		return err
	}
	if c.Type == "sqlite" {
		if err := m.validateSQLiteTarget(c.DBName); err != nil {
			return err
		}
	}
	names := []string{oldName, c.Name}
	sort.Strings(names)
	first := m.lockDBData(names[0])
	defer first()
	second := m.lockDBData(names[1])
	defer second()
	m.mu.Lock()
	defer m.mu.Unlock()
	old, exists := m.conns[oldName]
	if !exists {
		return fmt.Errorf("原数据库连接不存在，请刷新后重试")
	}
	if _, exists := m.conns[c.Name]; exists {
		return fmt.Errorf("数据库连接 %q 已存在", c.Name)
	}
	revision, err := m.dbRevisionLocked(oldName)
	if err != nil || c.Revision != revision {
		return fmt.Errorf("数据库连接已变化，请刷新后重新编辑")
	}
	if !c.PasswordSet && c.Password == "" {
		c.Password = old.Password
	}
	c.PasswordSet, c.Revision, c.CreateOnly = false, "", false
	candidate := make(map[string]proto.DBConn, len(m.conns))
	for name, existing := range m.conns {
		if name != oldName {
			candidate[name] = existing
		}
	}
	candidate[c.Name] = c
	if err := m.saveConnsLocked(candidate); err != nil {
		return err
	}
	m.conns = candidate
	m.invalidateDBDataLocked(oldName)
	m.invalidateDBDataLocked(c.Name)
	return nil
}

func (m *DBManager) Remove(name string) error {
	return m.RemoveExpected(name, "")
}

func (m *DBManager) RemoveExpected(name, expected string) error {
	unlock := m.lockDBData(name)
	defer unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.conns[name]; !ok {
		return fmt.Errorf("连接 %q 不存在", name)
	}
	if expected != "" {
		revision, err := m.dbRevisionLocked(name)
		if err != nil || expected != revision {
			return fmt.Errorf("数据库连接已变化，请刷新后重新删除")
		}
	}
	candidate := make(map[string]proto.DBConn, len(m.conns))
	for key, existing := range m.conns {
		if key != name {
			candidate[key] = existing
		}
	}
	if err := m.saveConnsLocked(candidate); err != nil {
		return err
	}
	m.conns = candidate
	m.invalidateDBDataLocked(name)
	return nil
}

// Ping 测试连接，返回 ok/延迟/版本信息
func (m *DBManager) Ping(name string) (map[string]any, error) {
	return m.PingExpected(name, "")
}

func (m *DBManager) PingExpected(name, expected string) (map[string]any, error) {
	unlock := m.lockDBDataRead(name)
	defer unlock()
	c, _, err := m.getDataConn(name, expected, false)
	if err != nil {
		return nil, err
	}
	switch {
	case c.Type == "redis":
		return redisPing(c)
	case c.Type == "mongodb":
		return mongoPing(c)
	case c.Type == "cache":
		return cachePing(c)
	case isSQLType(c.Type):
		return sqlPing(c)
	default:
		return nil, fmt.Errorf("未知类型 %q", c.Type)
	}
}

// Query 执行命令/查询
var sqlSelectInto = regexp.MustCompile(`(?i)\bINTO\b`)
var sqlExplainAnalyze = regexp.MustCompile(`(?i)^\s*EXPLAIN\s+ANALYZE\b`)

func (m *DBManager) Query(name, query string) (map[string]any, error) {
	return m.QueryExpected(name, query, "")
}

func (m *DBManager) QueryExpected(name, query, expected string) (map[string]any, error) {
	readOnly := false
	if configured, ok := m.get(name); ok && isSQLType(configured.Type) {
		if statements, err := splitSQLStatements(configured.Type, query); err == nil && len(statements) == 1 && !sqlSelectInto.MatchString(statements[0]) && !sqlExplainAnalyze.MatchString(statements[0]) {
			switch sqlStatementKeyword(statements[0]) {
			case "SELECT", "SHOW", "DESC", "DESCRIBE", "EXPLAIN":
				readOnly = true
			}
		}
	}
	var unlock func()
	if readOnly {
		unlock = m.lockDBDataRead(name)
	} else {
		unlock = m.lockDBData(name)
	}
	defer unlock()
	c, _, err := m.getDataConn(name, expected, false)
	if err != nil {
		return nil, err
	}
	if readOnly && !isSQLType(c.Type) {
		return nil, fmt.Errorf("数据库连接配置已变化，请重新执行")
	}
	switch {
	case c.Type == "redis":
		return redisQuery(c, query)
	case c.Type == "mongodb":
		return mongoQuery(c, query)
	case c.Type == "cache":
		return nil, fmt.Errorf("%s", errCacheConsoleUnsupported)
	case isSQLType(c.Type):
		return sqlQuery(c, query)
	default:
		return nil, fmt.Errorf("未知类型 %q", c.Type)
	}
}

// QueryBatchExpected executes a SQL script inside one transaction. Any failed
// statement rolls back earlier statements in the same batch.
func (m *DBManager) QueryBatchExpected(name, query, expected string) (map[string]any, error) {
	unlock := m.lockDBData(name)
	defer unlock()
	c, _, err := m.getDataConn(name, expected, false)
	if err != nil {
		return nil, err
	}
	if c.Type == "cache" {
		return nil, fmt.Errorf("%s", errCacheConsoleUnsupported)
	}
	if !isSQLType(c.Type) {
		return nil, fmt.Errorf("批量事务只支持 SQL 数据库")
	}
	return sqlBatchQuery(c, query)
}
