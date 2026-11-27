//go:build windows

package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A scanner that opens the new program without sharing read access makes
// validation wait instead of calling it the wrong file.
func TestWaitReadableWaitsForExclusiveScannerOnWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jarpilot-server.exe.new-1.exe")
	if err := os.WriteFile(path, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	hold := func(d time.Duration) {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(d, func() { _ = windows.CloseHandle(handle) })
	}
	hold(2 * time.Second)
	err := waitReadable(path, 200*time.Millisecond)
	if err == nil {
		t.Fatal("read an exclusively held file")
	}
	if message := unreadableProgram(err); strings.Contains(message, path) || !strings.Contains(message, "杀毒") {
		t.Fatalf("message %q", message)
	}
	if problem := serverProgramProblem(path, "windows", "amd64", "本控制端"); !strings.Contains(problem, "读取新程序失败") {
		t.Fatalf("held file reported as %q", problem)
	}
	start := time.Now()
	if err := waitReadable(path, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < time.Second {
		t.Fatal("waitReadable returned while the file was held")
	}
}

// A file antivirus refuses is explained, with what to do, instead of the raw
// Windows error and the internal upload path.
func TestInfectedUploadExplainedOnWindows(t *testing.T) {
	path := `D:\Tools\jarpilot-server\uploads\37034bccb38086ef.bin`
	infected := &os.PathError{Op: "open", Path: path, Err: windows.ERROR_VIRUS_INFECTED}
	for _, message := range []string{unreadableProgram(infected), stagedReadError(infected, `C:\fakepath\jarpilot-server-windows-amd64.exe`).Error()} {
		if !strings.Contains(message, infectedVerdict) || !strings.Contains(message, "保护历史记录") || strings.Contains(message, "uploads") {
			t.Fatalf("message %q", message)
		}
	}
	if message := stagedReadError(infected, `C:\fakepath\jarpilot-server-windows-amd64.exe`).Error(); !strings.Contains(message, "“jarpilot-server-windows-amd64.exe”") {
		t.Fatalf("file not named: %q", message)
	}
	other := &os.PathError{Op: "open", Path: path, Err: windows.ERROR_FILE_NOT_FOUND}
	if err := stagedReadError(other, "a.exe"); !errors.Is(err, other) {
		t.Fatalf("other error changed: %v", err)
	}
}
