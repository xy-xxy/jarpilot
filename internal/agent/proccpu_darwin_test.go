//go:build darwin

package agent

import (
	"testing"
	"time"
)

func TestParseDarwinCPUTime(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"01:02.50", 62500 * time.Millisecond},
		{"2:03:04", 2*time.Hour + 3*time.Minute + 4*time.Second},
		{"1-02:03:04", 26*time.Hour + 3*time.Minute + 4*time.Second},
	} {
		got, ok := parseDarwinCPUTime(tc.raw)
		if !ok || got != tc.want {
			t.Fatalf("%q: %v %v", tc.raw, got, ok)
		}
	}
}
