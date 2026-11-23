// Package pathsafe confines user-supplied relative paths to a base directory,
// rejecting traversal, Windows device names and symlink escapes. It is shared
// by the Agent (all file operations) and the Server (local log files).
package pathsafe

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidRelative reports whether p is a clean slash-separated relative path
// that is safe on every supported platform.
// validRelativePath uses the same conservative rules on every platform, including
// Windows drive-relative paths, alternate data streams and reserved device names.
func ValidRelative(p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.Contains(p, "..") || strings.ContainsAny(p, `\:`) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || strings.TrimRight(part, ". ") != part ||
			strings.ContainsAny(part, "<>\"|?*\x00") || strings.IndexFunc(part, func(r rune) bool { return r < 32 }) >= 0 {
			return false
		}
		device := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if device == "CON" || device == "PRN" || device == "AUX" || device == "NUL" || device == "CONIN$" || device == "CONOUT$" ||
			(len(device) == 4 && (strings.HasPrefix(device, "COM") || strings.HasPrefix(device, "LPT")) && device[3] >= '1' && device[3] <= '9') ||
			device == "COM¹" || device == "COM²" || device == "COM³" || device == "LPT¹" || device == "LPT²" || device == "LPT³" {
			return false
		}
	}
	return true
}

// ResolveExisting resolves symlinks in the longest existing ancestor, allowing
// callers to validate destinations whose final directories do not exist yet.
func ResolveExisting(p string) (string, error) {
	full, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		_, err := os.Lstat(full)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(full)
			if err != nil {
				return "", err
			}
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(full)
		if parent == full {
			return "", err
		}
		missing = append(missing, filepath.Base(full))
		full = parent
	}
}

func Contained(base, rel string) (string, error) {
	if !ValidRelative(rel) {
		return "", fmt.Errorf("非法相对路径 %q", rel)
	}
	root, err := ResolveExisting(base)
	if err != nil {
		return "", err
	}
	target := filepath.Join(base, filepath.FromSlash(rel))
	current := base
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		resolved, err := ResolveExisting(current)
		if err != nil {
			return "", err
		}
		relative, err := filepath.Rel(root, resolved)
		if err != nil || filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return "", fmt.Errorf("路径超出操作目录: %q", rel)
		}
	}
	return target, nil
}
