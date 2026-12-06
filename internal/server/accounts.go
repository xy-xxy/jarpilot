package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"jarpilot/internal/securefile"
)

const minAccountPasswordLength = 8

var accountNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

type accountRecord struct {
	Username string   `json:"username"`
	Role     string   `json:"role"`
	Hash     string   `json:"password_hash"`
	AllNodes *bool    `json:"all_nodes,omitempty"`
	NodeIDs  []string `json:"node_ids,omitempty"`
}

type accountView struct {
	Username string   `json:"username"`
	Role     string   `json:"role"`
	AllNodes bool     `json:"all_nodes"`
	NodeIDs  []string `json:"node_ids,omitempty"`
}

type accountStore struct {
	mu       sync.RWMutex
	path     string
	rolePath string
	users    map[string]accountRecord
	roles    map[string]roleDefinition
}

func openAccounts(path string, cfg *Config) (*accountStore, error) {
	store := &accountStore{path: path, users: make(map[string]accountRecord)}
	if err := store.loadRoles(); err != nil {
		return nil, err
	}
	data, err := securefile.ReadFile(path)
	if err == nil {
		var records []accountRecord
		if err := json.Unmarshal(data, &records); err != nil {
			return nil, fmt.Errorf("解析账号文件失败: %w", err)
		}
		for _, record := range records {
			if !validAccountName(record.Username) || !store.validRoleLocked(record.Role) || record.Hash == "" || store.users[record.Username].Username != "" {
				return nil, fmt.Errorf("账号文件包含无效或重复账号")
			}
			store.users[record.Username] = record
		}
		if !store.hasAdminLocked() {
			return nil, fmt.Errorf("账号文件缺少管理员账号")
		}
		return store, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	if cfg == nil || cfg.UIPassword == "" {
		return nil, fmt.Errorf("首次初始化账号需要 ui_password")
	}
	admin, err := newAccountRecord("admin", "admin", cfg.UIPassword)
	if err != nil {
		return nil, err
	}
	store.users[admin.Username] = admin
	if cfg.ViewerPassword != "" {
		viewer, err := newAccountRecord("viewer", "viewer", cfg.ViewerPassword)
		if err != nil {
			return nil, err
		}
		store.users[viewer.Username] = viewer
	}
	if err := store.saveLocked(store.users); err != nil {
		return nil, err
	}
	return store, nil
}

func validAccountName(name string) bool { return accountNamePattern.MatchString(name) }
func validAccountRole(role string) bool {
	return role == "admin" || role == "manager" || role == "operator" || role == "developer" || role == "viewer"
}

func validateAccountPassword(password string) error {
	if utf8.RuneCountInString(password) < minAccountPasswordLength || len(password) > 1024 {
		return fmt.Errorf("密码至少需要 %d 个字符，且不能超过 1024 字节", minAccountPasswordLength)
	}
	return nil
}

func newAccountRecord(username, role, password string) (accountRecord, error) {
	if !validAccountName(username) {
		return accountRecord{}, fmt.Errorf("用户名需为 3 至 32 位字母、数字、点、下划线或横线")
	}
	if !validAccountRole(role) {
		return accountRecord{}, fmt.Errorf("账号角色无效")
	}
	return newAccountRecordForRole(username, role, password)
}

func newAccountRecordForRole(username, role, password string) (accountRecord, error) {
	if !validAccountName(username) {
		return accountRecord{}, fmt.Errorf("用户名需为 3 至 32 位字母、数字、点、下划线或横线")
	}
	if password == "" {
		return accountRecord{}, fmt.Errorf("账号密码不能为空")
	}
	hash, err := bcrypt.GenerateFromPassword(passwordDigest(password), bcrypt.DefaultCost)
	if err != nil {
		return accountRecord{}, err
	}
	return accountRecord{Username: username, Role: role, Hash: string(hash)}, nil
}

func (s *accountStore) saveLocked(users map[string]accountRecord) error {
	names := make([]string, 0, len(users))
	for name := range users {
		names = append(names, name)
	}
	sort.Strings(names)
	records := make([]accountRecord, 0, len(names))
	for _, name := range names {
		records = append(records, users[name])
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return securefile.WriteFile(s.path, append(data, '\n'))
}

func cloneAccounts(users map[string]accountRecord) map[string]accountRecord {
	copyOf := make(map[string]accountRecord, len(users))
	for k, v := range users {
		v.NodeIDs = append([]string(nil), v.NodeIDs...)
		copyOf[k] = v
	}
	return copyOf
}

func (s *accountStore) hasAdminLocked() bool {
	for _, u := range s.users {
		if u.Role == "admin" {
			return true
		}
	}
	return false
}

func (s *accountStore) authenticate(username, password string) (accountRecord, bool) {
	s.mu.RLock()
	u, ok := s.users[username]
	s.mu.RUnlock()
	if !ok || bcrypt.CompareHashAndPassword([]byte(u.Hash), passwordDigest(password)) != nil {
		return accountRecord{}, false
	}
	return u, true
}

func (s *accountStore) current(username, hash, role string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	return ok && u.Hash == hash && u.Role == role
}

func (s *accountStore) list() []accountView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]accountView, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, accountView{Username: u.Username, Role: u.Role, AllNodes: accountAllNodes(u), NodeIDs: append([]string(nil), u.NodeIDs...)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}

func (s *accountStore) record(username string) (accountRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	return u, ok
}

func (s *accountStore) roleOf(username string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	return u.Role, ok
}

func accountAllNodes(u accountRecord) bool {
	return u.Role == "admin" || u.AllNodes == nil || *u.AllNodes
}

func (s *accountStore) canViewNode(username, nodeID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	if !ok {
		return false
	}
	if accountAllNodes(u) {
		return true
	}
	for _, id := range u.NodeIDs {
		if id == nodeID {
			return true
		}
	}
	return false
}

func (s *accountStore) allNodes(username string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	return ok && accountAllNodes(u)
}

func (s *accountStore) nodeIDs(username string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	if !ok {
		return nil
	}
	return append([]string(nil), u.NodeIDs...)
}

func (s *accountStore) setNodeAccess(username string, all bool, ids []string) error {
	if len(ids) > 1024 {
		return fmt.Errorf("单个账号最多授权 1024 台机器")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return fmt.Errorf("机器授权列表包含空值或重复节点")
		}
		seen[id] = true
	}
	if all && len(ids) != 0 {
		return fmt.Errorf("选择全部机器时无需填写机器 ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return fmt.Errorf("账号不存在")
	}
	if u.Role == "admin" && !all {
		return fmt.Errorf("超级管理员始终可查看全部机器")
	}
	u.AllNodes = &all
	u.NodeIDs = append([]string(nil), ids...)
	sort.Strings(u.NodeIDs)
	next := cloneAccounts(s.users)
	next[username] = u
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.users = next
	return nil
}

func managedByManager(actorRole []string) bool {
	return len(actorRole) > 0 && actorRole[0] == "manager"
}

func (s *accountStore) create(username, role, password string, actorRole ...string) error {
	if managedByManager(actorRole) && role == "admin" {
		return fmt.Errorf("管理员不能创建超级管理员账号")
	}
	if err := validateAccountPassword(password); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validRoleLocked(role) {
		return fmt.Errorf("账号角色无效")
	}
	u, err := newAccountRecordForRole(username, role, password)
	if err != nil {
		return err
	}
	all := role == "admin"
	u.AllNodes = &all
	if _, exists := s.users[username]; exists {
		return fmt.Errorf("账号已存在")
	}
	next := cloneAccounts(s.users)
	next[username] = u
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.users = next
	return nil
}

func (s *accountStore) setPassword(username, password string, actorRole ...string) error {
	if err := validateAccountPassword(password); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return fmt.Errorf("账号不存在")
	}
	if managedByManager(actorRole) && u.Role == "admin" {
		return fmt.Errorf("管理员不能管理超级管理员账号")
	}
	hash, err := bcrypt.GenerateFromPassword(passwordDigest(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	u.Hash = string(hash)
	next := cloneAccounts(s.users)
	next[username] = u
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.users = next
	return nil
}

func (s *accountStore) setRole(username, role string, actorRole ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validRoleLocked(role) {
		return fmt.Errorf("账号角色无效")
	}
	u, ok := s.users[username]
	if !ok {
		return fmt.Errorf("账号不存在")
	}
	if managedByManager(actorRole) && (u.Role == "admin" || role == "admin") {
		return fmt.Errorf("管理员不能修改超级管理员账号或授予该角色")
	}
	if u.Role == role {
		return nil
	}
	if u.Role == "admin" && role != "admin" {
		adminCount := 0
		for _, entry := range s.users {
			if entry.Role == "admin" {
				adminCount++
			}
		}
		if adminCount <= 1 {
			return fmt.Errorf("不能修改最后一个超级管理员的角色")
		}
	}
	u.Role = role
	next := cloneAccounts(s.users)
	next[username] = u
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.users = next
	return nil
}

func (s *accountStore) delete(username string, actorRole ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return fmt.Errorf("账号不存在")
	}
	if managedByManager(actorRole) && u.Role == "admin" {
		return fmt.Errorf("管理员不能删除超级管理员账号")
	}
	next := cloneAccounts(s.users)
	delete(next, username)
	if u.Role == "admin" {
		adminCount := 0
		for _, entry := range next {
			if entry.Role == "admin" {
				adminCount++
			}
		}
		if adminCount == 0 {
			return fmt.Errorf("不能删除最后一个管理员账号")
		}
	}
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.users = next
	return nil
}

func generateAccountPassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func passwordDigest(password string) []byte {
	sum := sha256.Sum256([]byte("jarpilot/account-password/v1\x00" + password))
	out := make([]byte, hex.EncodedLen(len(sum)))
	hex.Encode(out, sum[:])
	return out
}

// ResetAccountPassword is for local CLI recovery. The running Server must be
// restarted so it reloads the changed account file and invalidates sessions.
func ResetAccountPassword(path, username string) (string, error) {
	store, err := openAccounts(path, nil)
	if err != nil {
		return "", err
	}
	password, err := generateAccountPassword()
	if err != nil {
		return "", err
	}
	if err := store.setPassword(username, password); err != nil {
		return "", err
	}
	return password, nil
}

func ResetLegacyUIPassword(configPath string) (string, error) {
	cfg, err := LoadOrInitConfig(configPath)
	if err != nil {
		return "", err
	}
	password, err := generateAccountPassword()
	if err != nil {
		return "", err
	}
	cfg.UIPassword = password
	if err := saveServerConfig(configPath, cfg); err != nil {
		return "", err
	}
	return password, nil
}
