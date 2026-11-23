//go:build !windows

package securefile

import "os"

func replaceFile(tmp, path string) error { return os.Rename(tmp, path) }
