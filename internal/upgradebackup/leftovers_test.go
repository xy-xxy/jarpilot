package upgradebackup

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

var leftoverNow = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)

func writeLeftover(t *testing.T, path string, when time.Time) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantFiles(t *testing.T, exist bool, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); (err == nil) != exist {
			t.Errorf("%s: exists = %v, want %v", filepath.Base(path), err == nil, exist)
		}
	}
}

func TestPruneLeftoversKeepsLatestUpgrades(t *testing.T) {
	for _, name := range []string{"jarpilot-agent.bin", "jarpilot-agent.exe"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, name)
			suffix := ""
			if filepath.Ext(name) == ".exe" {
				suffix = ".exe"
			}
			day := func(i int) time.Time { return leftoverNow.Add(time.Duration(i-30) * 24 * time.Hour) }
			writeLeftover(t, exe, day(0))
			var old, kept []string
			for i := 1; i <= 17; i++ {
				id := fmt.Sprintf("%032x", i*7919)
				files := []string{writeLeftover(t, exe+".upgrade-helper-"+id+suffix, day(i))}
				// Failed and interrupted upgrades leave more than the helper. Some of
				// it carries the build time of the program, which must not age the
				// upgrade it belongs to.
				for _, extra := range []string{".upgrade-helper-" + id + suffix + ".ready", ".new-" + id + suffix, ".new-" + id + suffix + ".archive", ".failed-" + id + "-1795569317137000000"} {
					if i%3 == 2 {
						files = append(files, writeLeftover(t, exe+extra, day(-1000)))
					}
				}
				if i <= 2 {
					old = append(old, files...)
				} else {
					kept = append(kept, files...)
				}
			}
			untouched := []string{exe}
			id := fmt.Sprintf("%032x", 1)
			for _, name := range []string{
				filepath.Base(exe) + ".old-" + id, "jarpilot-server.upgrade-helper-" + id, "other." + filepath.Base(exe) + ".upgrade-helper-" + id,
				filepath.Base(exe) + ".upgrade-helper-" + id + ".bak", filepath.Base(exe) + ".upgrade-helper-" + id[1:], filepath.Base(exe) + ".upgrade-helper-" + id + "0",
				filepath.Base(exe) + ".new-notes", filepath.Base(exe) + ".conf",
			} {
				untouched = append(untouched, writeLeftover(t, filepath.Join(dir, name), day(-2000)))
			}
			folder := exe + ".new-" + fmt.Sprintf("%032x", 5)
			if err := os.Mkdir(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			untouched = append(untouched, folder)
			if runtime.GOOS != "windows" {
				link := exe + ".upgrade-helper-" + fmt.Sprintf("%032x", 6)
				if err := os.Symlink(exe, link); err != nil {
					t.Fatal(err)
				}
				untouched = append(untouched, link)
			}
			removed, err := pruneLeftovers(exe, 15, leftoverNow)
			if err != nil || removed != len(old) {
				t.Fatalf("removed %d of %d: %v", removed, len(old), err)
			}
			wantFiles(t, false, old...)
			wantFiles(t, true, kept...)
			wantFiles(t, true, untouched...)
			if removed, err = pruneLeftovers(exe, 15, leftoverNow); err != nil || removed != 0 {
				t.Fatalf("second run removed %d: %v", removed, err)
			}
		})
	}
}

// After the clock was set back, the running upgrade sorts behind older ones.
func TestPruneLeftoversSparesRunningUpgrade(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "server")
	running := writeLeftover(t, exe+".upgrade-helper-"+fmt.Sprintf("%032x", 99), leftoverNow.Add(-time.Minute))
	var later []string
	for i := 0; i < 16; i++ {
		later = append(later, writeLeftover(t, exe+".upgrade-helper-"+fmt.Sprintf("%032x", i), leftoverNow.Add(time.Duration(i+1)*24*time.Hour)))
	}
	if removed, err := pruneLeftovers(exe, 15, leftoverNow); err != nil || removed != 0 {
		t.Fatalf("removed %d: %v", removed, err)
	}
	wantFiles(t, true, append(later, running)...)
}

func TestPruneLeftoversContinuesAfterFailure(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the test may not write to")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "server")
	for i := 0; i < 3; i++ {
		writeLeftover(t, exe+".upgrade-helper-"+fmt.Sprintf("%032x", i), leftoverNow.Add(-time.Duration(i+2)*time.Hour))
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if removed, err := pruneLeftovers(exe, 1, leftoverNow); err == nil || removed != 0 {
		t.Fatalf("removed %d, error %v", removed, err)
	}
}

func TestPruneLeftoversRejectsUnsafeParameters(t *testing.T) {
	if _, err := pruneLeftovers("server", 15, leftoverNow); err == nil {
		t.Fatal("relative program accepted")
	}
	if _, err := pruneLeftovers(filepath.Join(t.TempDir(), "server"), 0, leftoverNow); err == nil {
		t.Fatal("zero retention accepted")
	}
}
