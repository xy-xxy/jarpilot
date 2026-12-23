package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// webTimesMaxEntries bounds one scan of a frontend directory; past it the
	// newest time found so far is reported.
	webTimesMaxEntries = 20000
	// webTimesReuse is how long a scan is reused while the directory itself
	// stays unchanged. Changes made through JarPilot invalidate it at once.
	webTimesReuse = 60 * time.Second
)

var errWebTimesLimit = errors.New("web times scan limit")

// webTimeCache is one frontend directory's last scan.
type webTimeCache struct {
	rootModNano int64
	sampledAt   time.Time
	updatedMS   int64
}

// fileTimesSnapshot is what Status needs from the spec to read file times
// outside the supervisor lock.
type fileTimesSnapshot struct {
	name         string
	jar          string
	container    bool
	exec0        string
	workDir      string
	webDirs      []string
	frontendOnly bool
	servicesDir  string
}

// fileTimesSnapshotLocked is called with s.mu held.
func (s *Supervisor) fileTimesSnapshotLocked() fileTimesSnapshot {
	snap := fileTimesSnapshot{
		name: s.spec.Name, jar: s.spec.JarPath, container: s.spec.Container != nil,
		workDir: s.spec.WorkDir, frontendOnly: s.spec.FrontendOnly,
		webDirs:     append([]string(nil), s.spec.WebDirs...),
		servicesDir: s.paths.ServicesDir(),
	}
	if len(s.spec.Exec) > 0 {
		snap.exec0 = s.spec.Exec[0]
	}
	return snap
}

// InvalidateFileTimes drops cached frontend scans so the next status reports
// the current times. Call it after anything changes a service's files.
func (s *Supervisor) InvalidateFileTimes() {
	s.fileTimesMu.Lock()
	s.webTimes = nil
	s.fileTimesGen++
	s.fileTimesMu.Unlock()
}

// fillUpdateTimes sets the backend and frontend last-update times. It reads
// the disk and must run without s.mu.
func (s *Supervisor) fillUpdateTimes(st *Status, snap fileTimesSnapshot) {
	st.BackendUpdatedAt = backendUpdatedAt(snap)
	if len(snap.webDirs) == 0 {
		s.fileTimesMu.Lock()
		s.webTimes = nil
		s.fileTimesMu.Unlock()
		return
	}
	times := s.webUpdatedTimes(snap.webDirs)
	if len(times) == 0 {
		return
	}
	st.WebUpdatedAt = times
	for _, ms := range times {
		if ms > st.FrontendUpdatedAt {
			st.FrontendUpdatedAt = ms
		}
	}
}

func backendUpdatedAt(snap fileTimesSnapshot) int64 {
	if snap.frontendOnly {
		return 0
	}
	path := ""
	switch {
	case snap.jar != "":
		path = snap.jar
	case snap.container:
		if snap.name == "" || snap.servicesDir == "" {
			return 0
		}
		path = filepath.Join(snap.servicesDir, snap.name+".yaml")
	case snap.exec0 != "":
		// Only a program given by a path is looked at; $PATH is not searched.
		if filepath.IsAbs(snap.exec0) {
			path = snap.exec0
		} else if snap.workDir != "" && filepath.IsAbs(snap.workDir) && strings.ContainsAny(snap.exec0, `/\`) {
			path = filepath.Join(snap.workDir, snap.exec0)
		}
	}
	if path == "" {
		return 0
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return 0
	}
	if ms := fi.ModTime().UnixMilli(); ms > 0 {
		return ms
	}
	return 0
}

// webUpdatedTimes returns each existing frontend directory's newest
// modification time, keyed by the directory as configured.
func (s *Supervisor) webUpdatedTimes(dirs []string) map[string]int64 {
	type result struct {
		dir   string
		root  int64
		ms    int64
		found bool
		fresh bool // scanned now, to be cached
	}
	s.fileTimesMu.Lock()
	gen := s.fileTimesGen
	cached := make(map[string]webTimeCache, len(s.webTimes))
	for dir, entry := range s.webTimes {
		cached[dir] = entry
	}
	s.fileTimesMu.Unlock()

	now := time.Now()
	results := make([]result, 0, len(dirs))
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		// Only absolute, non-root directories are scanned: a hand-written "/",
		// "C:\\" or relative path would walk the whole disk or the Agent's
		// working directory.
		cleaned := filepath.Clean(dir)
		if !filepath.IsAbs(dir) || filepath.Dir(cleaned) == cleaned {
			results = append(results, result{dir: dir})
			continue
		}
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			results = append(results, result{dir: dir})
			continue
		}
		root := fi.ModTime().UnixNano()
		if entry, ok := cached[dir]; ok && entry.rootModNano == root && now.Sub(entry.sampledAt) < webTimesReuse && now.Sub(entry.sampledAt) >= 0 {
			results = append(results, result{dir: dir, root: root, ms: entry.updatedMS, found: true})
			continue
		}
		results = append(results, result{dir: dir, root: root, ms: scanWebUpdatedAt(dir, fi, webTimesMaxEntries), found: true, fresh: true})
	}

	out := make(map[string]int64, len(results))
	s.fileTimesMu.Lock()
	// A scan that raced an invalidation may have missed the change; it is
	// reported once but not kept.
	keep := s.fileTimesGen == gen
	if keep {
		next := make(map[string]webTimeCache, len(results))
		for _, r := range results {
			if !r.found {
				continue
			}
			if r.fresh {
				next[r.dir] = webTimeCache{rootModNano: r.root, sampledAt: now, updatedMS: r.ms}
			} else if entry, ok := s.webTimes[r.dir]; ok {
				next[r.dir] = entry
			}
		}
		s.webTimes = next
	}
	s.fileTimesMu.Unlock()
	for _, r := range results {
		if r.found && r.ms > 0 {
			out[r.dir] = r.ms
		}
	}
	return out
}

// skipWebTimesName reports JarPilot's own temporary upload and swap names.
func skipWebTimesName(name string) bool {
	return name == ".jpup.zip" || strings.HasSuffix(name, ".jptmp") ||
		strings.HasPrefix(name, ".jarpilot-web-") || strings.HasPrefix(name, ".web-backup-")
}

// scanWebUpdatedAt walks at most limit entries under root and
// returns the newest modification time of root, its subdirectories and
// regular files. Symbolic links are neither followed nor counted.
func scanWebUpdatedAt(root string, rootInfo os.FileInfo, limit int) int64 {
	newest := rootInfo.ModTime().UnixMilli()
	count := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if path == root {
			if err != nil {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		count++
		if count > limit {
			return errWebTimesLimit
		}
		if d.Type()&os.ModeSymlink != 0 || skipWebTimesName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if ms := info.ModTime().UnixMilli(); ms > newest {
			newest = ms
		}
		return nil
	})
	if newest < 0 {
		return 0
	}
	return newest
}
