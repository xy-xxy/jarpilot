package agent

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestLinuxProcessStart(t *testing.T) {
	stat := "123 (java name) ) S " + strings.Repeat("0 ", 18) + "123456 0 0"
	got, err := linuxProcessStart([]byte(stat))
	if err != nil || got != "123456" {
		t.Fatalf("start=%q err=%v", got, err)
	}
	for _, state := range []string{"Z", "X", "x"} {
		if _, err := linuxProcessStart([]byte(strings.Replace(stat, ") S ", ") "+state+" ", 1))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("state %s: %v", state, err)
		}
	}
	for _, bad := range []string{"", "123 (java) S 0", strings.Replace(stat, "123456", "bad", 1)} {
		if _, err := linuxProcessStart([]byte(bad)); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid data treated as exited: %q %v", bad, err)
		}
	}
}
