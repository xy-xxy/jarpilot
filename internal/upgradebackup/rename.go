package upgradebackup

import (
	"os"
	"time"
)

// On Windows, antivirus, endpoint security and indexing services open a
// program they have just seen written or started without sharing delete
// access while they scan it. Renaming it then fails with "being used by
// another process" until they let go, usually within seconds.

// Rename renames an upgrade file, retrying while another process briefly holds
// it, for at most timeout.
func Rename(from, to string, timeout time.Duration) error {
	return retryBusy(time.Now().Add(timeout), FileBusy, func() error { return os.Rename(from, to) })
}

// WaitReleased waits, for at most timeout in all, until no other process
// holds the files in a way that would make renaming them fail. An upgrade
// calls it before it starts swapping programs, so that a scan still running
// does not make it roll back halfway.
func WaitReleased(timeout time.Duration, paths ...string) error {
	deadline := time.Now().Add(timeout)
	for _, path := range paths {
		path := path
		if err := retryBusy(deadline, FileBusy, func() error { return checkReleased(path) }); err != nil {
			return err
		}
	}
	return nil
}

// RetryBusy runs op again while it fails because another process briefly
// holds a file, for at most timeout, and returns its last error.
func RetryBusy(timeout time.Duration, op func() error) error {
	return retryBusy(time.Now().Add(timeout), FileBusy, op)
}

// FileBusy reports whether err means another process holds the file for now.
func FileBusy(err error) bool {
	return err != nil && fileBusy(err)
}

// FileInfected reports whether err means antivirus judged the file a virus or
// potentially unwanted software and will not let it be opened or run; it may
// also have removed it. Waiting does not help: someone has to allow the file.
func FileInfected(err error) bool {
	return err != nil && fileInfected(err)
}

func retryBusy(deadline time.Time, busy func(error) bool, op func() error) error {
	delay := 50 * time.Millisecond
	for {
		err := op()
		if err == nil || !busy(err) {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return err
		}
		if delay > remaining {
			delay = remaining
		}
		time.Sleep(delay)
		if delay < time.Second {
			delay *= 2
		}
	}
}
