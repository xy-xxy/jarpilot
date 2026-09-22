package agent

import (
	"fmt"
	"path/filepath"
	"sort"
	"sync"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

// DBManager 管理本节点配置的数据库连接（redis/mysql/oracle，可多条）
type DBManager struct {
	mu    sync.Mutex
	path  string
	conns map[string]proto.DBConn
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
	list := make([]proto.DBConn, 0, len(m.conns))
	for _, c := range m.conns {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	data, err := yaml.Marshal(list)
	if err != nil {
		return err
	}
	return securefile.WriteFile(m.path, data)
}

func validDBType(t string) bool { return t == "redis" || t == "mysql" || t == "oracle" }

// List 返回全部连接（去掉密码）
func (m *DBManager) List() []proto.DBConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]proto.DBConn, 0, len(m.conns))
	for _, c := range m.conns {
		c.Password = ""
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
	if c.Name == "" {
		return fmt.Errorf("连接名不能为空")
	}
	if !validDBType(c.Type) {
		return fmt.Errorf("未知数据库类型 %q（redis/mysql/oracle）", c.Type)
	}
	if c.Host == "" || c.Port <= 0 {
		return fmt.Errorf("host/port 必填")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// 未显式设置密码且留空 → 保留原密码（改配置不必重填）；显式设置则按填的来（空=清空）
	if !c.PasswordSet && c.Password == "" {
		if old, ok := m.conns[c.Name]; ok {
			c.Password = old.Password
		}
	}
	c.PasswordSet = false // 不持久化该标记
	m.conns[c.Name] = c
	return m.saveLocked()
}

func (m *DBManager) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.conns[name]; !ok {
		return fmt.Errorf("连接 %q 不存在", name)
	}
	delete(m.conns, name)
	return m.saveLocked()
}

// Ping 测试连接，返回 ok/延迟/版本信息
func (m *DBManager) Ping(name string) (map[string]any, error) {
	c, ok := m.get(name)
	if !ok {
		return nil, fmt.Errorf("连接 %q 不存在", name)
	}
	switch c.Type {
	case "redis":
		return redisPing(c)
	case "mysql", "oracle":
		return sqlPing(c)
	default:
		return nil, fmt.Errorf("未知类型 %q", c.Type)
	}
}

// Query 执行命令/查询
func (m *DBManager) Query(name, query string) (map[string]any, error) {
	c, ok := m.get(name)
	if !ok {
		return nil, fmt.Errorf("连接 %q 不存在", name)
	}
	switch c.Type {
	case "redis":
		return redisQuery(c, query)
	case "mysql", "oracle":
		return sqlQuery(c, query)
	default:
		return nil, fmt.Errorf("未知类型 %q", c.Type)
	}
}
