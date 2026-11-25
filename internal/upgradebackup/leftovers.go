package upgradebackup

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	upgradesKept = 15
	// Never touch an upgrade that may still be running, whatever the clock says
	// about its place among the others.
	leftoverMinAge = time.Hour
)

// What one upgrade leaves next to the program: the helper that restarted it,
// and after a failure or an interruption the new program or its package. The
// replaced program itself (.old-) is a backup and belongs to Prune.
var leftoverName = regexp.MustCompile(`^\.(?:upgrade-helper|new|failed)-([0-9a-f]{32})(?:\.exe)?(?:\.ready|\.archive|-[0-9]+)?$`)

// CleanOnStart removes what upgrades of the running program left behind, except
// for the latest ones. Running at startup covers every upgrade, including those
// performed by an older program that did not clean up.
func CleanOnStart() {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	removed := 0
	if err == nil {
		removed, err = pruneLeftovers(exe, upgradesKept, time.Now())
	}
	if removed > 0 {
		log.Printf("已清理 %d 个升级残留文件，保留最近 %d 次升级", removed, upgradesKept)
	}
	if err != nil {
		log.Printf("升级残留文件清理失败: %v", err)
	}
}

// pruneLeftovers keeps the files of the latest upgrades and reports the first
// failure after trying the rest.
func pruneLeftovers(executable string, keep int, now time.Time) (int, error) {
	if keep < 1 || !filepath.IsAbs(executable) {
		return 0, fmt.Errorf("升级残留清理参数无效")
	}
	dir, base := filepath.Dir(executable), filepath.Base(executable)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	type upgrade struct {
		id     string
		latest time.Time
		paths  []string
	}
	byID := map[string]*upgrade{}
	var upgrades []*upgrade
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), base) {
			continue
		}
		match := leftoverName.FindStringSubmatch(strings.TrimPrefix(entry.Name(), base))
		if match == nil {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		u := byID[match[1]]
		if u == nil {
			u = &upgrade{id: match[1]}
			byID[u.id] = u
			upgrades = append(upgrades, u)
		}
		u.paths = append(u.paths, path)
		if info.ModTime().After(u.latest) {
			u.latest = info.ModTime()
		}
	}
	sort.Slice(upgrades, func(i, j int) bool {
		if upgrades[i].latest.Equal(upgrades[j].latest) {
			return upgrades[i].id > upgrades[j].id
		}
		return upgrades[i].latest.After(upgrades[j].latest)
	})
	removed := 0
	var failed error
	for i, u := range upgrades {
		if i < keep || now.Sub(u.latest) < leftoverMinAge {
			continue
		}
		for _, path := range u.paths {
			if err := os.Remove(path); err == nil {
				removed++
			} else if failed == nil && !os.IsNotExist(err) {
				failed = err
			}
		}
	}
	return removed, failed
}
