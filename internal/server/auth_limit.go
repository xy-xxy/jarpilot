package server

import (
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	authAttemptWindow = 10 * time.Minute
	authLockDuration  = 15 * time.Minute
	authFailureLimit  = 8
	authLimitMaxIPs   = 8192
)

type authAttempt struct {
	count       int
	windowStart time.Time
	lockedUntil time.Time
	updatedAt   time.Time
}

type authLimiter struct {
	mu      sync.Mutex
	attempt map[string]authAttempt
}

func newAuthLimiter() *authLimiter { return &authLimiter{attempt: make(map[string]authAttempt)} }

func clientIP(remote, forwarded string, trusted []string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = strings.Trim(remote, "[]")
	}
	if host == "" {
		host = "unknown"
	}
	if !trustedProxy(host, trusted) {
		return host
	}
	chain := strings.Split(forwarded, ",")
	current := host
	for i := len(chain) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(chain[i])
		parsed := net.ParseIP(strings.Trim(candidate, "[]"))
		if parsed == nil {
			break
		}
		current = parsed.String()
		if !trustedProxy(current, trusted) {
			break
		}
	}
	return current
}

func trustedProxy(ip string, trusted []string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, rule := range trusted {
		rule = strings.TrimSpace(rule)
		if exact := net.ParseIP(rule); exact != nil && exact.Equal(parsed) {
			return true
		}
		if _, network, err := net.ParseCIDR(rule); err == nil && network.Contains(parsed) {
			return true
		}
	}
	return false
}

func (l *authLimiter) retryAfter(ip string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.attempt[ip]
	if !ok || !a.lockedUntil.After(now) {
		return 0
	}
	return a.lockedUntil.Sub(now)
}

func (l *authLimiter) failure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ip == "" {
		ip = "unknown"
	}
	a, ok := l.attempt[ip]
	if !ok {
		if len(l.attempt) >= authLimitMaxIPs {
			for key, old := range l.attempt {
				if now.Sub(old.updatedAt) > authLockDuration && !old.lockedUntil.After(now) {
					delete(l.attempt, key)
				}
			}
			if len(l.attempt) >= authLimitMaxIPs {
				return
			}
		}
		a = authAttempt{windowStart: now}
	} else if now.Sub(a.windowStart) >= authAttemptWindow {
		a = authAttempt{windowStart: now}
	}
	a.count++
	a.updatedAt = now
	if a.count >= authFailureLimit {
		a.lockedUntil = now.Add(authLockDuration)
	}
	l.attempt[ip] = a
}

func (l *authLimiter) success(ip string) {
	l.mu.Lock()
	delete(l.attempt, ip)
	l.mu.Unlock()
}

func retrySeconds(d time.Duration) string {
	seconds := int(d.Seconds())
	if time.Duration(seconds)*time.Second < d {
		seconds++
	}
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}
