// Package securefile stores configuration containing credentials with owner-only
// permissions. On Windows, access control remains governed by the directory ACL.
package securefile

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Restrict tightens an existing file before it is used, including files created
// by older versions with broader permissions.
func Restrict(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(0o600)
}

func ReadFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// WriteFile replaces path atomically: a crash or power loss leaves either the
// old contents or the new contents, never a truncated file. If the platform
// refuses the replacement (for example Windows while a scanner holds the file
// open, or a directory the process cannot write), it falls back to rewriting
// the file in place as earlier versions did.
func WriteFile(path string, data []byte) error {
	// Replace the target of a symlink rather than the link itself.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := writeTemp(path, data)
	if err != nil {
		if os.IsPermission(err) {
			return writeInPlace(path, data)
		}
		return err
	}
	for attempt := 0; ; attempt++ {
		if err = replaceFile(tmp, path); err == nil {
			return nil
		}
		if attempt == replaceRetries {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 20 * time.Millisecond)
	}
	os.Remove(tmp)
	if fallbackErr := writeInPlace(path, data); fallbackErr != nil {
		return fmt.Errorf("%v（原地写入也失败: %v）", err, fallbackErr)
	}
	return nil
}

const replaceRetries = 5

func writeTemp(path string, data []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	fail := func(err error) (string, error) {
		f.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// writeInPlace is the pre-atomic behaviour, kept as a fallback.
func writeInPlace(path string, data []byte) error {
	// Do not truncate until the permissions on an existing file are tightened.
	// The mode passed to OpenFile only applies when creating a new file.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Close()
}
