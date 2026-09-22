// Package securefile stores configuration containing credentials with owner-only
// permissions. On Windows, access control remains governed by the directory ACL.
package securefile

import (
	"io"
	"os"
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

func WriteFile(path string, data []byte) error {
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
