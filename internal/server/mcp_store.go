package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"jarpilot/internal/securefile"
)

// MCP access lets an AI assistant on the LAN (Claude Code, Cursor and other
// MCP clients) operate the Server as an account: it connects to /mcp with a
// bearer token bound to that account, and every call goes through the same
// handlers, permissions, machine access and audit as the browser.

const (
	mcpFileName           = "mcp.json"
	mcpTokenPrefix        = "jpmcp_"
	mcpUploadTicketPrefix = "jpupl_"
	mcpUploadTicketTTL    = 30 * time.Minute
	maxMCPUploadTickets   = 256
	maxMCPTokens          = 100
	mcpUseSaveEvery       = time.Minute // last-use times are written at most this often
	maxMCPTokenName       = 40
	mcpTokenLifetime      = 10 * 365 * 24 * time.Hour
)

type mcpSettings struct {
	Enabled bool `json:"enabled"`
	// LANOnly accepts only loopback, private and link-local client addresses.
	LANOnly bool `json:"lan_only"`
}

type mcpToken struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	ReadOnly bool   `json:"read_only,omitempty"`
	// Hash is the SHA-256 of the token; the token itself is shown once.
	Hash       string     `json:"hash"`
	Hint       string     `json:"hint"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	LastIP     string     `json:"last_ip,omitempty"`
}

// mcpTokenView is what the settings page lists; it never carries the hash.
type mcpTokenView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Username   string     `json:"username"`
	ReadOnly   bool       `json:"read_only"`
	Hint       string     `json:"hint"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	LastIP     string     `json:"last_ip,omitempty"`
	Expired    bool       `json:"expired"`
}

type mcpFile struct {
	Settings mcpSettings `json:"settings"`
	Tokens   []mcpToken  `json:"tokens"`
}

type mcpUploadTicket struct {
	hash          string
	parentTokenID string
	targetPath    string
	expiresAt     time.Time
}

type mcpStore struct {
	path string
	mu   sync.Mutex
	file mcpFile
	// loadErr keeps a damaged mcp.json untouched: MCP stays off and nothing
	// is saved until it is repaired.
	loadErr       error
	lastSave      time.Time
	unsaved       bool
	uploadTickets []mcpUploadTicket
}

var (
	errMCPDisabled      = errors.New("MCP 访问未开启，请超级管理员在控制端首页“MCP 接入”里开启")
	errMCPToken         = errors.New("MCP 令牌无效、已撤销或已过期")
	errMCPNotLAN        = errors.New("MCP 只允许局域网地址访问。经过反向代理时，请在 server.yaml 的 trusted_proxies 里加入代理地址；确需从其他网络访问时，在“MCP 接入”里取消“仅允许局域网地址”")
	errMCPTokenFull     = fmt.Errorf("MCP 令牌最多 %d 个，请先撤销不用的令牌", maxMCPTokens)
	errMCPBadTokenName  = fmt.Errorf("令牌名称不能为空，最多 %d 个字", maxMCPTokenName)
	errMCPTokenNotFound = errors.New("令牌不存在")
	errMCPTokenExpired  = errors.New("该令牌已过期，请撤销后重新生成")
)

func newMCPStore(dataDir string) *mcpStore {
	s := &mcpStore{path: filepath.Join(dataDir, mcpFileName), file: mcpFile{Settings: mcpSettings{LANOnly: true}}}
	data, err := securefile.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		s.loadErr = err
	default:
		var file mcpFile
		if err := json.Unmarshal(data, &file); err != nil {
			s.loadErr = err
		} else {
			s.file = file
		}
	}
	return s
}

func (s *mcpStore) brokenLocked() error {
	if s.loadErr != nil {
		return fmt.Errorf("MCP 配置 %s 读取失败（%v），请修复或删除该文件后重启控制端", mcpFileName, s.loadErr)
	}
	return nil
}

func (s *mcpStore) saveLocked() error {
	if err := s.brokenLocked(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.file, "", "  ")
	if err != nil {
		return err
	}
	if err := securefile.WriteFile(s.path, data); err != nil {
		return err
	}
	s.lastSave, s.unsaved = time.Now(), false
	return nil
}

func (s *mcpStore) settings() (mcpSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return mcpSettings{}, err
	}
	return s.file.Settings, nil
}

func (s *mcpStore) setSettings(settings mcpSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.file.Settings
	s.file.Settings = settings
	if err := s.saveLocked(); err != nil {
		s.file.Settings = previous
		return err
	}
	return nil
}

func (t mcpToken) view(now time.Time) mcpTokenView {
	return mcpTokenView{ID: t.ID, Name: t.Name, Username: t.Username, ReadOnly: t.ReadOnly, Hint: t.Hint, CreatedBy: t.CreatedBy,
		CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, LastUsedAt: t.LastUsedAt, LastIP: t.LastIP, Expired: t.expired(now)}
}

func (t mcpToken) expired(now time.Time) bool { return t.ExpiresAt != nil && !now.Before(*t.ExpiresAt) }

func (s *mcpStore) list() ([]mcpTokenView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]mcpTokenView, 0, len(s.file.Tokens))
	for _, t := range s.file.Tokens {
		out = append(out, t.view(now))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func validMCPTokenName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > maxMCPTokenName || strings.IndexFunc(name, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return errMCPBadTokenName
	}
	return nil
}

// create issues a token for username and returns it once; only its hash is kept.
func (s *mcpStore) create(name, username, creator string, readOnly bool, lifetime time.Duration) (string, mcpTokenView, error) {
	name = strings.TrimSpace(name)
	if err := validMCPTokenName(name); err != nil {
		return "", mcpTokenView{}, err
	}
	if lifetime < 0 || lifetime > mcpTokenLifetime {
		return "", mcpTokenView{}, fmt.Errorf("有效期无效")
	}
	var id [8]byte
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", mcpTokenView{}, err
	}
	if _, err := rand.Read(id[:]); err != nil {
		return "", mcpTokenView{}, err
	}
	token := mcpTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	now := time.Now().UTC().Truncate(time.Second)
	record := mcpToken{ID: hex.EncodeToString(id[:]), Name: name, Username: username, ReadOnly: readOnly, Hash: mcpTokenHash(token),
		Hint: token[len(token)-4:], CreatedBy: creator, CreatedAt: now}
	if lifetime > 0 {
		expires := now.Add(lifetime)
		record.ExpiresAt = &expires
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return "", mcpTokenView{}, err
	}
	if len(s.file.Tokens) >= maxMCPTokens {
		return "", mcpTokenView{}, errMCPTokenFull
	}
	s.file.Tokens = append(s.file.Tokens, record)
	if err := s.saveLocked(); err != nil {
		s.file.Tokens = s.file.Tokens[:len(s.file.Tokens)-1]
		return "", mcpTokenView{}, err
	}
	return token, record.view(now), nil
}

func (s *mcpStore) rename(id, name string) (string, mcpTokenView, error) {
	name = strings.TrimSpace(name)
	if err := validMCPTokenName(name); err != nil {
		return "", mcpTokenView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return "", mcpTokenView{}, err
	}
	for i := range s.file.Tokens {
		if s.file.Tokens[i].ID == id {
			oldName := s.file.Tokens[i].Name
			s.file.Tokens[i].Name = name
			if err := s.saveLocked(); err != nil {
				s.file.Tokens[i].Name = oldName
				return "", mcpTokenView{}, err
			}
			return oldName, s.file.Tokens[i].view(time.Now()), nil
		}
	}
	return "", mcpTokenView{}, errMCPTokenNotFound
}

func (s *mcpStore) reset(id, newName string) (string, string, mcpTokenView, error) {
	newName = strings.TrimSpace(newName)
	if newName != "" {
		if err := validMCPTokenName(newName); err != nil {
			return "", "", mcpTokenView{}, err
		}
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", "", mcpTokenView{}, err
	}
	raw := mcpTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return "", "", mcpTokenView{}, err
	}
	now := time.Now()
	for i := range s.file.Tokens {
		if s.file.Tokens[i].ID != id {
			continue
		}
		prev := s.file.Tokens[i]
		if prev.expired(now) {
			return "", "", mcpTokenView{}, errMCPTokenExpired
		}
		updated := prev
		if newName != "" {
			updated.Name = newName
		}
		updated.Hash = mcpTokenHash(raw)
		updated.Hint = raw[len(raw)-4:]
		updated.LastUsedAt = nil
		updated.LastIP = ""
		s.file.Tokens[i] = updated
		if err := s.saveLocked(); err != nil {
			s.file.Tokens[i] = prev
			return "", "", mcpTokenView{}, err
		}
		s.dropUploadTicketsForParentLocked(id)
		return raw, prev.Name, updated.view(now), nil
	}
	return "", "", mcpTokenView{}, errMCPTokenNotFound
}

func (s *mcpStore) delete(id string) (mcpToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return mcpToken{}, err
	}
	for i, t := range s.file.Tokens {
		if t.ID == id {
			previous := append([]mcpToken(nil), s.file.Tokens...)
			s.file.Tokens = append(s.file.Tokens[:i:i], s.file.Tokens[i+1:]...)
			if err := s.saveLocked(); err != nil {
				s.file.Tokens = previous
				return mcpToken{}, err
			}
			s.dropUploadTicketsForParentLocked(id)
			return t, nil
		}
	}
	return mcpToken{}, errMCPTokenNotFound
}

// revokeMissing drops tokens whose account no longer exists, so that an
// account created later under the same name does not inherit them.
func (s *mcpStore) revokeMissing(exists func(username string) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != nil {
		return nil
	}
	kept := s.file.Tokens[:0:0]
	for _, t := range s.file.Tokens {
		if exists(t.Username) {
			kept = append(kept, t)
		}
	}
	if len(kept) == len(s.file.Tokens) {
		return nil
	}
	previous := s.file.Tokens
	s.file.Tokens = kept
	if err := s.saveLocked(); err != nil {
		s.file.Tokens = previous
		return err
	}
	validIDs := make(map[string]bool, len(s.file.Tokens))
	for _, t := range s.file.Tokens {
		validIDs[t.ID] = true
	}
	keptTickets := s.uploadTickets[:0]
	for _, ut := range s.uploadTickets {
		if validIDs[ut.parentTokenID] {
			keptTickets = append(keptTickets, ut)
		}
	}
	s.uploadTickets = keptTickets
	return nil
}

func mcpTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// use finds an unexpired token, records when and from where it was used, and
// returns it. Use times are saved at most once a minute.
func (s *mcpStore) use(token, ip string, now time.Time) (mcpToken, error) {
	if !strings.HasPrefix(token, mcpTokenPrefix) || len(token) > 128 {
		return mcpToken{}, errMCPToken
	}
	hash := mcpTokenHash(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return mcpToken{}, err
	}
	if !s.file.Settings.Enabled {
		return mcpToken{}, errMCPDisabled
	}
	for i := range s.file.Tokens {
		t := &s.file.Tokens[i]
		if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(hash)) != 1 {
			continue
		}
		if t.expired(now) {
			return mcpToken{}, errMCPToken
		}
		used := now.UTC().Truncate(time.Second)
		t.LastUsedAt, t.LastIP = &used, ip
		s.unsaved = true
		if now.Sub(s.lastSave) >= mcpUseSaveEvery {
			_ = s.saveLocked() // a failed write only loses the last-use time
		}
		return *t, nil
	}
	return mcpToken{}, errMCPToken
}

// current returns the token with this ID while MCP is on, it has not expired,
// and (when hash is non-empty) its secret has not been rotated.
func (s *mcpStore) current(id, hash string, now time.Time) (mcpToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return mcpToken{}, err
	}
	if !s.file.Settings.Enabled {
		return mcpToken{}, errMCPDisabled
	}
	for _, t := range s.file.Tokens {
		if t.ID == id && !t.expired(now) {
			if hash != "" && subtle.ConstantTimeCompare([]byte(t.Hash), []byte(hash)) != 1 {
				return mcpToken{}, errMCPToken
			}
			return t, nil
		}
	}
	return mcpToken{}, errMCPToken
}

// flush writes pending last-use times, on shutdown and from the settings page.
func (s *mcpStore) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsaved {
		_ = s.saveLocked()
	}
}

func (s *mcpStore) dropUploadTicketsForParentLocked(parentID string) {
	kept := s.uploadTickets[:0]
	for _, ut := range s.uploadTickets {
		if ut.parentTokenID != parentID {
			kept = append(kept, ut)
		}
	}
	s.uploadTickets = kept
}

func (s *mcpStore) pruneExpiredUploadTicketsLocked(now time.Time) {
	kept := s.uploadTickets[:0]
	for _, ut := range s.uploadTickets {
		if now.Before(ut.expiresAt) {
			kept = append(kept, ut)
		}
	}
	s.uploadTickets = kept
}

// issueUploadTicket mints a short-lived, single-path upload credential bound
// to parentTokenID so curl commands handed to AI models never echo permanent
// jpmcp_ tokens in clear text.
func (s *mcpStore) issueUploadTicket(parentTokenID, targetPath string, now time.Time) (string, time.Time, error) {
	if parentTokenID == "" || !strings.HasPrefix(targetPath, "/api/") {
		return "", time.Time{}, fmt.Errorf("上传目标路径无效")
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", time.Time{}, err
	}
	raw := mcpUploadTicketPrefix + base64.RawURLEncoding.EncodeToString(random)
	hash := mcpTokenHash(raw)
	expires := now.Add(mcpUploadTicketTTL)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return "", time.Time{}, err
	}
	if !s.file.Settings.Enabled {
		return "", time.Time{}, errMCPDisabled
	}
	foundParent := false
	for _, t := range s.file.Tokens {
		if t.ID == parentTokenID && !t.expired(now) {
			if t.ReadOnly {
				return "", time.Time{}, errors.New("只读 MCP 令牌不能上传文件")
			}
			if t.ExpiresAt != nil && t.ExpiresAt.Before(expires) {
				expires = *t.ExpiresAt
			}
			foundParent = true
			break
		}
	}
	if !foundParent {
		return "", time.Time{}, errMCPToken
	}
	s.pruneExpiredUploadTicketsLocked(now)
	if len(s.uploadTickets) >= maxMCPUploadTickets {
		copy(s.uploadTickets, s.uploadTickets[1:])
		s.uploadTickets = s.uploadTickets[:maxMCPUploadTickets-1]
	}
	s.uploadTickets = append(s.uploadTickets, mcpUploadTicket{
		hash:          hash,
		parentTokenID: parentTokenID,
		targetPath:    targetPath,
		expiresAt:     expires,
	})
	return raw, expires, nil
}

// useUploadTicket validates an unexpired jpupl_ upload ticket and confirms its
// parent jpmcp_ token is still active.
func (s *mcpStore) useUploadTicket(ticket, ip string, now time.Time) (mcpUploadTicket, mcpToken, error) {
	if !strings.HasPrefix(ticket, mcpUploadTicketPrefix) || len(ticket) > 128 {
		return mcpUploadTicket{}, mcpToken{}, errMCPToken
	}
	hash := mcpTokenHash(ticket)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.brokenLocked(); err != nil {
		return mcpUploadTicket{}, mcpToken{}, err
	}
	if !s.file.Settings.Enabled {
		return mcpUploadTicket{}, mcpToken{}, errMCPDisabled
	}
	s.pruneExpiredUploadTicketsLocked(now)
	var matched *mcpUploadTicket
	for i := range s.uploadTickets {
		ut := &s.uploadTickets[i]
		if subtle.ConstantTimeCompare([]byte(ut.hash), []byte(hash)) == 1 {
			copyUT := *ut
			matched = &copyUT
			break
		}
	}
	if matched == nil {
		return mcpUploadTicket{}, mcpToken{}, errMCPToken
	}
	for i := range s.file.Tokens {
		t := &s.file.Tokens[i]
		if t.ID == matched.parentTokenID && !t.expired(now) {
			used := now.UTC().Truncate(time.Second)
			t.LastUsedAt, t.LastIP = &used, ip
			s.unsaved = true
			if now.Sub(s.lastSave) >= mcpUseSaveEvery {
				_ = s.saveLocked()
			}
			return *matched, *t, nil
		}
	}
	return mcpUploadTicket{}, mcpToken{}, errMCPToken
}
