package upgradebackup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Prune keeps at most keep prior program binaries for one exact executable.
// The protected path is retained during a just-completed upgrade, even if its
// original build timestamp is older than the other backups.
func Prune(executable string, keep int, protected string) (int, error) {
	if keep < 1 || !filepath.IsAbs(executable) {
		return 0, fmt.Errorf("备份清理参数无效")
	}
	dir, prefix := filepath.Dir(executable), filepath.Base(executable)+".old-"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	type backup struct {
		path     string
		modified time.Time
	}
	var backups []backup
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !validID(strings.TrimPrefix(name, prefix)) {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		backups = append(backups, backup{path: path, modified: info.ModTime()})
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].modified.Equal(backups[j].modified) {
			return backups[i].path > backups[j].path
		}
		return backups[i].modified.After(backups[j].modified)
	})
	if protected != "" && (filepath.Dir(protected) != dir || !strings.HasPrefix(filepath.Base(protected), prefix) || !validID(strings.TrimPrefix(filepath.Base(protected), prefix))) {
		return 0, fmt.Errorf("受保护备份不属于目标程序")
	}
	limitOthers := keep
	for _, item := range backups {
		if item.path == protected {
			limitOthers--
			break
		}
	}
	retainedOthers := 0
	removed := 0
	for _, item := range backups {
		if item.path == protected {
			continue
		}
		if retainedOthers < limitOthers {
			retainedOthers++
			continue
		}
		if err := os.Remove(item.path); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
