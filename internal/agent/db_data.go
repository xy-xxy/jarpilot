package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

const (
	dbDataTokenLifetime = 10 * time.Minute
	dbDataTokenMaxCount = 512
	dbDataTokenMaxBytes = 16 << 20
	dbDataTokenMaxEntry = 2 << 20
)

type dbDataToken struct {
	name, revision, kind, target string
	value                        any
	created, expires             time.Time
	size                         int
}

type dbDataState struct {
	locks     map[string]*sync.RWMutex
	readSlots map[string]chan struct{}
	revisions map[string]string
	secret    []byte
	sequence  uint64
	tokens    map[string]dbDataToken
	tokenSize int
}

func (m *DBManager) dataStateLocked() *dbDataState {
	if m.data == nil {
		m.data = &dbDataState{locks: map[string]*sync.RWMutex{}, readSlots: map[string]chan struct{}{}, revisions: map[string]string{}, tokens: map[string]dbDataToken{}}
	}
	return m.data
}

// Configuration changes and operations for the same connection share this lock.
// Always acquire it before m.mu, so a configuration cannot change mid-operation.
func (m *DBManager) lockDBData(name string) func() {
	m.mu.Lock()
	state := m.dataStateLocked()
	lock := state.locks[name]
	if lock == nil {
		lock = &sync.RWMutex{}
		state.locks[name] = lock
	}
	m.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// Independent read-only SQL statements may share a configured connection.
// Configuration changes, writes, and transaction batches still take the
// exclusive lock; the slots bound simultaneous database sessions.
func (m *DBManager) lockDBDataRead(name string) func() {
	m.mu.Lock()
	state := m.dataStateLocked()
	lock := state.locks[name]
	if lock == nil {
		lock = &sync.RWMutex{}
		state.locks[name] = lock
	}
	slots := state.readSlots[name]
	if slots == nil {
		slots = make(chan struct{}, 64)
		state.readSlots[name] = slots
	}
	m.mu.Unlock()
	slots <- struct{}{}
	lock.RLock()
	return func() { lock.RUnlock(); <-slots }
}

func (m *DBManager) dbRevisionLocked(name string) (string, error) {
	state := m.dataStateLocked()
	if revision := state.revisions[name]; revision != "" {
		return revision, nil
	}
	if state.secret == nil {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return "", fmt.Errorf("无法初始化数据库操作凭据: %w", err)
		}
		state.secret = key
	}
	state.sequence++
	mac := hmac.New(sha256.New, state.secret)
	_, _ = fmt.Fprintf(mac, "%d:%s", state.sequence, name)
	revision := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	state.revisions[name] = revision
	return revision, nil
}

func (m *DBManager) getDataConn(name, expected string, requireExpected bool) (proto.DBConn, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.conns[name]
	if !ok {
		return c, "", fmt.Errorf("数据库连接 %q 不存在，请刷新连接列表", name)
	}
	if c.Type == "sqlite" {
		if err := m.validateSQLiteTarget(c.DBName); err != nil {
			return c, "", err
		}
	}
	revision, err := m.dbRevisionLocked(name)
	if err != nil {
		return c, "", err
	}
	if (requireExpected && expected == "") || (expected != "" && expected != revision) {
		return c, "", fmt.Errorf("数据库连接配置已变化或缺少版本信息，请重新打开该连接")
	}
	c.Revision = revision
	return c, revision, nil
}

func (m *DBManager) invalidateDBDataLocked(name string) {
	state := m.dataStateLocked()
	delete(state.revisions, name)
	for token, entry := range state.tokens {
		if entry.name == name {
			delete(state.tokens, token)
			state.tokenSize -= entry.size
		}
	}
}

// Snapshots are private Agent data, never a client-supplied WHERE expression.
// Callers must treat value as immutable after handing it to this cache.
func (m *DBManager) issueDBDataToken(name, revision, kind, target string, value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("无法保存数据库行快照: %w", err)
	}
	if len(encoded) > dbDataTokenMaxEntry {
		return "", fmt.Errorf("数据过大，不能生成安全编辑快照")
	}
	var key [24]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", fmt.Errorf("无法生成数据库操作凭据: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(key[:])
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.dataStateLocked()
	if _, ok := m.conns[name]; !ok || state.revisions[name] != revision {
		return "", fmt.Errorf("数据库连接已变化，请重新读取数据")
	}
	now := time.Now()
	for id, entry := range state.tokens {
		if !entry.expires.After(now) {
			delete(state.tokens, id)
			state.tokenSize -= entry.size
		}
	}
	for len(state.tokens) >= dbDataTokenMaxCount || state.tokenSize+len(encoded) > dbDataTokenMaxBytes {
		oldestID := ""
		var oldest time.Time
		for id, entry := range state.tokens {
			if oldestID == "" || entry.created.Before(oldest) {
				oldestID, oldest = id, entry.created
			}
		}
		if oldestID == "" {
			break
		}
		state.tokenSize -= state.tokens[oldestID].size
		delete(state.tokens, oldestID)
	}
	state.tokens[token] = dbDataToken{name: name, revision: revision, kind: kind, target: target, value: value,
		created: now, expires: now.Add(dbDataTokenLifetime), size: len(encoded)}
	state.tokenSize += len(encoded)
	return token, nil
}

// A write consumes its token once, even if a later database operation fails.
// Retrying requires rereading the target instead of replaying an old snapshot.
func (m *DBManager) takeDBDataToken(token, name, revision, kind, target string) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.dataStateLocked()
	entry, ok := state.tokens[token]
	if !ok || token == "" || entry.name != name || entry.revision != revision || entry.kind != kind || entry.target != target || state.revisions[name] != revision {
		return nil, fmt.Errorf("操作凭据无效或已过期，请重新读取数据后再试")
	}
	delete(state.tokens, token)
	state.tokenSize -= entry.size
	if !entry.expires.After(time.Now()) {
		return nil, fmt.Errorf("操作凭据已过期，请重新读取数据后再试")
	}
	return entry.value, nil
}

func (m *DBManager) Data(p proto.DBDataPayload) (map[string]any, error) {
	c, ok := m.get(p.Name)
	if !ok {
		return nil, fmt.Errorf("数据库连接 %q 不存在", p.Name)
	}
	switch {
	case sqlDataSupported(c.Type):
		return m.SQLData(p)
	case c.Type == "redis":
		return m.RedisData(p)
	case c.Type == "mongodb":
		return nil, fmt.Errorf("MongoDB 连接请在命令控制台执行查询；可视化表格管理暂不支持")
	case c.Type == "cache":
		return nil, fmt.Errorf("%s", errCacheConsoleUnsupported)
	default:
		return nil, fmt.Errorf("未知数据库类型 %q", c.Type)
	}
}
