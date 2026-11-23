package securefile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestExistingFilePermissions(t *testing.T) {
	for _, operation := range []string{"read", "restrict", "write"} {
		t.Run(operation, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secret.yaml")
			if err := os.WriteFile(path, []byte("old secret with trailing bytes"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			want := "old secret with trailing bytes"
			switch operation {
			case "read":
				got, err := ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("ReadFile = %q, %v", got, err)
				}
			case "restrict":
				if err := Restrict(path); err != nil {
					t.Fatal(err)
				}
			case "write":
				want = "new secret"
				if err := WriteFile(path, []byte(want)); err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != want {
				t.Fatalf("file contents = %q, %v; want %q", got, err, want)
			}
			assertPrivate(t, path)
		})
	}
}

func TestNewFilePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.yaml")
	if err := WriteFile(path, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	assertPrivate(t, path)
}

func TestWriteFileLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accounts.json")
	for _, content := range []string{"first version that is long", "second"} {
		if err := WriteFile(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("contents = %q, %v; want %q", got, err, content)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("directory entries = %v, want only accounts.json", names)
	}
}

func TestWriteFileFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.yaml")
	link := filepath.Join(dir, "link.yaml")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := WriteFile(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced by regular file: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Fatalf("target contents = %q, %v", got, err)
	}
}

func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	if _, err := ReadFile(path); !os.IsNotExist(err) {
		t.Fatalf("ReadFile error = %v, want not found", err)
	}
	if err := Restrict(path); !os.IsNotExist(err) {
		t.Fatalf("Restrict error = %v, want not found", err)
	}
}

func assertPrivate(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return // Windows privacy is controlled by ACLs, not Unix permission bits.
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("file mode = %04o, want 0600", got)
	}
}

// Earlier versions only needed write access to the file itself; keep working
// when the directory does not allow creating the temporary file.
func TestWriteFileFallsBackWhenDirectoryIsReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permission bits are not enforced here")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	if err := WriteFile(path, []byte("new contents")); err != nil {
		t.Fatalf("write with read-only directory: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new contents" {
		t.Fatalf("contents = %q", got)
	}
}
