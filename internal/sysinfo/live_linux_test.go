//go:build linux

package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCgroupHeadroom(t *testing.T) {
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, self string
		files      map[string]string
		want       uint64
		ok         bool
	}{
		{"v2 unlimited", "0::/system.slice/a.service\n", map[string]string{"system.slice/a.service/memory.max": "max\n", "system.slice/a.service/memory.current": "10\n"}, 0, false},
		{"v2 parent is tighter", "0::/a/b\n", map[string]string{"a/b/memory.max": "1000", "a/b/memory.current": "100", "a/memory.max": "500", "a/memory.current": "400"}, 100, true},
		{"v2 over the limit", "0::/a\n", map[string]string{"a/memory.max": "100", "a/memory.current": "150"}, 0, true},
		{"v1", "5:cpu,cpuacct:/a\n4:memory:/a\n", map[string]string{"memory/a/memory.limit_in_bytes": "1000", "memory/a/memory.usage_in_bytes": "400", "memory/memory.limit_in_bytes": "9223372036854771712", "memory/memory.usage_in_bytes": "1"}, 600, true},
		{"container root", "0::/docker/abc\n", map[string]string{"memory.max": "900", "memory.current": "200"}, 700, true},
	} {
		dir := t.TempDir()
		self := filepath.Join(dir, "cgroup")
		write(self, tc.self)
		for name, content := range tc.files {
			write(filepath.Join(dir, "fs", name), content)
		}
		if got, ok := cgroupHeadroom(self, filepath.Join(dir, "fs")); got != tc.want || ok != tc.ok {
			t.Errorf("%s: %d %v, want %d %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseCommitHeadroom(t *testing.T) {
	if got, ok := parseCommitHeadroom("CommitLimit:    1000 kB\nCommitted_AS:    400 kB\n"); !ok || got != 600*1024 {
		t.Fatalf("headroom = %d %v", got, ok)
	}
	if got, ok := parseCommitHeadroom("CommitLimit:    1000 kB\nCommitted_AS:    4000 kB\n"); !ok || got != 0 {
		t.Fatalf("overcommitted headroom = %d %v", got, ok)
	}
}
