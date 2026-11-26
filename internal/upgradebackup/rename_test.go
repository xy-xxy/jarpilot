package upgradebackup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var errScanning = errors.New("being used by another process")

func isScanning(err error) bool { return errors.Is(err, errScanning) }

func TestRetryBusyWaitsForRelease(t *testing.T) {
	calls := 0
	err := retryBusy(time.Now().Add(5*time.Second), isScanning, func() error {
		calls++
		if calls < 4 {
			return errScanning
		}
		return nil
	})
	if err != nil || calls != 4 {
		t.Fatalf("err=%v calls=%d, want success on the fourth try", err, calls)
	}
}

func TestRetryBusyStopsOnOtherErrors(t *testing.T) {
	other := errors.New("no such file")
	calls := 0
	err := retryBusy(time.Now().Add(5*time.Second), isScanning, func() error {
		calls++
		return other
	})
	if err != other || calls != 1 {
		t.Fatalf("err=%v calls=%d, want the error at once", err, calls)
	}
}

func TestRetryBusyGivesUpAtDeadline(t *testing.T) {
	start := time.Now()
	calls := 0
	err := retryBusy(start.Add(300*time.Millisecond), isScanning, func() error {
		calls++
		return errScanning
	})
	elapsed := time.Since(start)
	if !errors.Is(err, errScanning) || calls < 2 {
		t.Fatalf("err=%v calls=%d, want the busy error after retries", err, calls)
	}
	if elapsed < 300*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("gave up after %v, want about 300ms", elapsed)
	}
}

func TestRenameAndWaitReleased(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := os.WriteFile(from, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WaitReleased(time.Second, from); err != nil {
		t.Fatal(err)
	}
	if err := Rename(from, to, time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); err != nil {
		t.Fatal(err)
	}
	if err := Rename(from, to, time.Second); !os.IsNotExist(err) {
		t.Fatalf("renaming a missing file: %v, want not exist without retrying", err)
	}
	if FileBusy(nil) {
		t.Fatal("nil is not busy")
	}
}
