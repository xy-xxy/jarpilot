package agent

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

// DBManager 管理本节点配置的数据库连接（redis/mysql/oracle/dm，可多条）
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

func validDBType(t string) bool { return t == "redis" || t == "mysql" || t == "oracle" || t == "dm" }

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
	if strings.TrimSpace(c.Name) == "" || len(c.Name) > 128 || strings.ContainsAny(c.Name, "/\\") || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 {
		return fmt.Errorf("连接名不能为空、不能含斜杠或控制字符且不能超过 128 字节")
	}
	if !validDBType(c.Type) {
		return fmt.Errorf("未知数据库类型 %q（redis/mysql/oracle/dm）", c.Type)
	}
	if strings.TrimSpace(c.Host) == "" || c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("主机必填，端口须为 1 至 65535")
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
	unlock := m.lockDBData(name)
	defer unlock()
	c, _, err := m.getDataConn(name, expected, false)
	if err != nil {
		return nil, err
	}
	switch c.Type {
	case "redis":
		return redisPing(c)
	case "mysql", "oracle", "dm":
		return sqlPing(c)
	default:
		return nil, fmt.Errorf("未知类型 %q", c.Type)
	}
}

// Query 执行命令/查询
func (m *DBManager) Query(name, query string) (map[string]any, error) {
	return m.QueryExpected(name, query, "")
}

func (m *DBManager) QueryExpected(name, query, expected string) (map[string]any, error) {
	unlock := m.lockDBData(name)
	defer unlock()
	c, _, err := m.getDataConn(name, expected, false)
	if err != nil {
		return nil, err
	}
	switch c.Type {
	case "redis":
		return redisQuery(c, query)
	case "mysql", "oracle", "dm":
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
	if c.Type != "mysql" && c.Type != "oracle" && c.Type != "dm" {
		return nil, fmt.Errorf("批量事务只支持 SQL 数据库")
	}
	return sqlBatchQuery(c, query)
}
