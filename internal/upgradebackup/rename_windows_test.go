//go:build windows

package upgradebackup

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// holdLikeScanner opens path the way a virus scanner does, sharing read and
// write but not delete, and closes it after hold.
func holdLikeScanner(t *testing.T, path string, hold time.Duration) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(hold, func() { _ = windows.CloseHandle(handle) })
}

func TestRenameWaitsForScannerOnWindows(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new.exe"), filepath.Join(dir, "agent.exe")
	if err := os.WriteFile(from, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	holdLikeScanner(t, from, 2*time.Second)
	if err := os.Rename(from, to); !FileBusy(err) {
		t.Fatalf("plain rename while held: %v, want a sharing violation", err)
	}
	if err := WaitReleased(200*time.Millisecond, from); !FileBusy(err) {
		t.Fatalf("short wait while held: %v, want busy", err)
	}
	start := time.Now()
	if err := WaitReleased(10*time.Second, from); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < time.Second {
		t.Fatal("WaitReleased returned while the file was still held")
	}

	holdLikeScanner(t, from, time.Second)
	if err := Rename(from, to, 10*time.Second); err != nil {
		t.Fatalf("rename after release: %v", err)
	}
	if _, err := os.Stat(to); err != nil {
		t.Fatal(err)
	}
}

// A file antivirus refuses is reported as such and not waited for.
func TestFileInfectedOnWindows(t *testing.T) {
	for _, err := range []error{
		&os.PathError{Op: "open", Path: `D:\data\uploads\a.bin`, Err: windows.ERROR_VIRUS_INFECTED},
		fmt.Errorf("暂存: %w", &os.PathError{Op: "open", Path: "a.exe", Err: windows.ERROR_VIRUS_DELETED}),
	} {
		if !FileInfected(err) || FileBusy(err) {
			t.Fatalf("%v: infected %v busy %v", err, FileInfected(err), FileBusy(err))
		}
	}
	if FileInfected(&os.PathError{Op: "open", Path: "a.exe", Err: windows.ERROR_SHARING_VIOLATION}) || FileInfected(nil) {
		t.Fatal("a busy file or no error counted as infected")
	}
}
