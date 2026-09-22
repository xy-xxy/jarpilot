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
