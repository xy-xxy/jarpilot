package server

import (
	"testing"
	"time"
)

func TestClientIPUsesForwardedChainOnlyFromTrustedProxy(t *testing.T) {
	trusted := []string{"127.0.0.1", "10.0.0.0/8"}
	if got := clientIP("203.0.113.8:443", "198.51.100.4", trusted); got != "203.0.113.8" {
		t.Fatalf("untrusted peer accepted forwarded address: %s", got)
	}
	if got := clientIP("127.0.0.1:443", "198.51.100.4, 10.1.2.3", trusted); got != "198.51.100.4" {
		t.Fatalf("trusted proxy chain resolved to %s", got)
	}
}

func TestAuthLimiterLocksAndExpires(t *testing.T) {
	l := newAuthLimiter()
	now := time.Now()
	for i := 0; i < authFailureLimit; i++ {
		l.failure("192.0.2.10", now)
	}
	if got := l.retryAfter("192.0.2.10", now); got != authLockDuration {
		t.Fatalf("lock remaining=%s, want %s", got, authLockDuration)
	}
	if got := l.retryAfter("192.0.2.10", now.Add(authLockDuration)); got != 0 {
		t.Fatalf("expired lock remaining=%s, want 0", got)
	}
	l.success("192.0.2.10")
	if got := l.retryAfter("192.0.2.10", now); got != 0 {
		t.Fatalf("successful login did not clear lock: %s", got)
	}
}
