package upgradebackup

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPruneKeepsTenAndCurrentBackup(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "jarpilot-agent.exe")
	var paths []string
	for i := 0; i < 12; i++ {
		path := fmt.Sprintf("%s.old-%032x", exe, i)
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		when := time.Unix(int64(1000+i), 0)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	unrelated := filepath.Join(dir, "jarpilot-server.exe.old-"+fmt.Sprintf("%032x", 88))
	if err := os.WriteFile(unrelated, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := Prune(exe, 10, paths[0])
	if err != nil || removed != 2 {
		t.Fatalf("prune: %d %v", removed, err)
	}
	if _, err := os.Stat(paths[0]); err != nil {
		t.Fatalf("current backup removed: %v", err)
	}
	for _, path := range paths[3:] {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("new backup removed: %s: %v", path, err)
		}
	}
	for _, path := range paths[1:3] {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("old backup retained: %s: %v", path, err)
		}
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("other executable touched: %v", err)
	}
}

func TestPruneRejectsUnsafeTargetAndIgnoresNonBackups(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "server")
	if _, err := Prune("relative", 10, ""); err == nil {
		t.Fatal("relative target accepted")
	}
	if _, err := Prune(exe, 0, ""); err == nil {
		t.Fatal("zero retention accepted")
	}
	if _, err := Prune(exe, 10, filepath.Join(dir, "other.old-"+fmt.Sprintf("%032x", 1))); err == nil {
		t.Fatal("unrelated protected path accepted")
	}
	lookalike := exe + ".old-not-an-id"
	if err := os.WriteFile(lookalike, []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}
	var linked string
	if runtime.GOOS != "windows" {
		linked = exe + ".old-" + fmt.Sprintf("%032x", 2)
		if err := os.Symlink(lookalike, linked); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := Prune(exe, 10, "")
	if err != nil || removed != 0 {
		t.Fatalf("unexpected cleanup: %d %v", removed, err)
	}
	if _, err := os.Stat(lookalike); err != nil {
		t.Fatalf("lookalike removed: %v", err)
	}
	if linked != "" {
		if _, err := os.Lstat(linked); err != nil {
			t.Fatalf("symlink removed: %v", err)
		}
	}
}
