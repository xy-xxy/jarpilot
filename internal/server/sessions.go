package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName = "jarpilot_session"
	sessionLifetime   = 12 * time.Hour
	maxSessions       = 4096
)

type principal struct {
	Username string
	Role     string
	RoleID   string
	CSRF     string
	Session  bool
	Hash     string
	// MCPToken, MCPName and MCPHash identify the MCP token a request came with;
	// ReadOnly limits such a token to reading.
	MCPToken string
	MCPName  string
	MCPHash  string
	ReadOnly bool
}

type principalContextKey struct{}

type browserSession struct {
	principal
	Expires time.Time
	Seen    time.Time
}

type sessionStore struct {
	mu    sync.Mutex
	items map[[32]byte]browserSession
}

func newSessionStore() *sessionStore { return &sessionStore{items: make(map[[32]byte]browserSession)} }

func randomSessionValue() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *sessionStore) issue(w http.ResponseWriter, p principal, secure bool) error {
	id, err := randomSessionValue()
	if err != nil {
		return err
	}
	csrf, err := randomSessionValue()
	if err != nil {
		return err
	}
	p.CSRF, p.Session = csrf, true
	s.mu.Lock()
	if len(s.items) >= maxSessions {
		oldestKey := [32]byte{}
		oldestTime := time.Time{}
		for key, item := range s.items {
			if oldestTime.IsZero() || item.Expires.Before(oldestTime) {
				oldestKey, oldestTime = key, item.Expires
			}
		}
		delete(s.items, oldestKey)
	}
	s.items[sha256.Sum256([]byte(id))] = browserSession{principal: p, Expires: time.Now().Add(sessionLifetime), Seen: time.Now()}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secure, MaxAge: int(sessionLifetime.Seconds())})
	return nil
}

func (s *sessionStore) lookup(r *http.Request, accounts *accountStore) (principal, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || len(cookie.Value) < 32 || len(cookie.Value) > 128 {
		return principal{}, false
	}
	key := sha256.Sum256([]byte(cookie.Value))
	s.mu.Lock()
	item, ok := s.items[key]
	if ok && time.Now().After(item.Expires) {
		delete(s.items, key)
		ok = false
	}
	if ok {
		item.Seen = time.Now()
		s.items[key] = item
	}
	s.mu.Unlock()
	if !ok {
		return principal{}, false
	}
	roleID := item.RoleID
	if roleID == "" {
		roleID = item.Role
	}
	if accounts != nil && !accounts.current(item.Username, item.Hash, roleID) {
		s.revoke(r)
		return principal{}, false
	}
	return item.principal, true
}

// online counts accounts and sessions that made a request within the window.
func (s *sessionStore) online(window time.Duration) (users, sessions int) {
	now, names := time.Now(), map[string]bool{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.items {
		if now.After(item.Expires) || now.Sub(item.Seen) > window {
			continue
		}
		sessions++
		names[item.Username] = true
	}
	return len(names), sessions
}

func (s *sessionStore) revoke(r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		s.mu.Lock()
		delete(s.items, sha256.Sum256([]byte(cookie.Value)))
		s.mu.Unlock()
	}
}

func (s *sessionStore) revokeUser(username string) {
	s.mu.Lock()
	for key, item := range s.items {
		if item.Username == username {
			delete(s.items, key)
		}
	}
	s.mu.Unlock()
}

func clearSessionCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secure, MaxAge: -1})
}

func secureBrowserCookie(r *http.Request, trusted []string) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && trustedProxy(host, trusted) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	if origin, ok := parseOrigin(r.Header.Get("Origin")); ok && origin.Scheme == "https" {
		return true
	}
	return false
}

func withPrincipal(r *http.Request, p principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalContextKey{}, p))
}
