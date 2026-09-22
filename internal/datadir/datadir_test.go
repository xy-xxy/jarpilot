package datadir

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultBesideExecutableAndEnvironment(t *testing.T) {
	t.Setenv("JARPILOT_TEST_HOME", "")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"jarpilot-server", "jarpilot-agent"} {
		want := filepath.Join(filepath.Dir(exe), name)
		if got := Default("JARPILOT_TEST_HOME", name); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	t.Setenv("JARPILOT_TEST_HOME", "explicit-relative-dir")
	if got := Default("JARPILOT_TEST_HOME", "jarpilot-server"); got != "explicit-relative-dir" {
		t.Fatalf("environment ignored: %s", got)
	}
}

func TestExecutableSymlinkUsesRealDirectory(t *testing.T) {
	actual, entry := t.TempDir(), t.TempDir()
	exe := filepath.Join(actual, "jarpilot-server.bin")
	if err := os.WriteFile(exe, []byte("executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(entry, "jarpilot-server")
	if err := os.Symlink(exe, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, err := besideExecutable(link, "jarpilot-server")
	real, _ := filepath.EvalSymlinks(actual)
	if err != nil || got != filepath.Join(real, "jarpilot-server") {
		t.Fatalf("wrong symlink base: %q, %v", got, err)
	}
}

func TestResolveMakesAbsoluteAndRejectsFiles(t *testing.T) {
	got, err := Resolve("relative-data")
	want, _ := filepath.Abs("relative-data")
	if err != nil || got != want {
		t.Fatalf("resolve = %q, %v", got, err)
	}
	if _, err := Resolve(""); err == nil {
		t.Fatal("missing executable path fell back to cwd")
	}
	file := filepath.Join(t.TempDir(), "jarpilot-agent")
	if err := os.WriteFile(file, []byte("original binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(file); err == nil || !strings.Contains(err.Error(), "--data-dir") {
		t.Fatalf("unclear collision error: %v", err)
	}
	contents, _ := os.ReadFile(file)
	if string(contents) != "original binary" {
		t.Fatal("binary was modified")
	}
}
