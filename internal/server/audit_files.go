package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"jarpilot/internal/logfile"
	"jarpilot/internal/upgradebackup"
)

// The operation record is one file a day, named by the local date its
// entries carry, and the last 30 days stay as they are. On the first write
// of a day, the files past that go into a zip a month (audit-2006-01.zip,
// beside them) and are then removed; the zips are kept. The audit.log (and
// audit.log.1) of earlier versions is split into the daily files on first
// use.

const (
	auditKeepDays     = 30
	auditFilePrefix   = "audit-"
	auditFileSuffix   = ".log"
	auditArchiveExt   = ".zip"
	auditDayLayout    = "2006-01-02"
	auditMonthLayout  = "2006-01"
	auditRenameWindow = 5 * time.Second
)

func auditArchiveName(month string) string { return auditFilePrefix + month + auditArchiveExt }

// auditArchiveMonth is the month of a monthly zip, or false for any other file.
func auditArchiveMonth(name string) (string, bool) {
	if !strings.HasPrefix(name, auditFilePrefix) || !strings.HasSuffix(name, auditArchiveExt) {
		return "", false
	}
	month := strings.TrimSuffix(strings.TrimPrefix(name, auditFilePrefix), auditArchiveExt)
	if _, err := time.Parse(auditMonthLayout, month); err != nil {
		return "", false
	}
	return month, true
}

func auditFileName(day string) string { return auditFilePrefix + day + auditFileSuffix }

// auditFileDay is the day of a daily file, or false for any other file.
func auditFileDay(name string) (string, bool) {
	if !strings.HasPrefix(name, auditFilePrefix) || !strings.HasSuffix(name, auditFileSuffix) {
		return "", false
	}
	day := strings.TrimSuffix(strings.TrimPrefix(name, auditFilePrefix), auditFileSuffix)
	if _, err := time.Parse(auditDayLayout, day); err != nil {
		return "", false
	}
	return day, true
}

// auditDay is the day an entry belongs to: the date its time names.
func auditDay(entryTime string, fallback time.Time) string {
	if len(entryTime) >= len(auditDayLayout) {
		if _, err := time.Parse(auditDayLayout, entryTime[:len(auditDayLayout)]); err == nil {
			return entryTime[:len(auditDayLayout)]
		}
	}
	return fallback.Format(auditDayLayout)
}

// auditCutoff is the first day kept.
func auditCutoff(now time.Time) string {
	return now.AddDate(0, 0, -(auditKeepDays - 1)).Format(auditDayLayout)
}

func (a *Auditor) write(e AuditEntry) {
	data, err := json.Marshal(e)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prepareLocked()
	if err := a.appendLocked(auditDay(e.Time, a.now()), [][]byte{data}); err != nil {
		log.Printf("写入操作记录失败: %v", err)
	}
}

func (a *Auditor) appendLocked(day string, lines [][]byte) error {
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, line := range lines {
		buf.Write(line)
		buf.WriteByte('\n')
	}
	f, err := os.OpenFile(filepath.Join(a.dir, auditFileName(day)), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(buf.Bytes())
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// prepareLocked moves the earlier audit.log in once, and removes the files
// past the kept days once a day.
func (a *Auditor) prepareLocked() {
	if !a.moved {
		a.moved = true
		a.moveEarlierLocked()
	}
	if today := a.now().Format(auditDayLayout); a.pruned != today {
		a.pruned = today
		a.pruneLocked()
	}
}

// moveEarlierLocked splits audit.log.1 and audit.log, oldest first, into the
// daily files by the date of each entry, then removes them; days past the
// kept ones are archived right after. A symlink or unreadable file is left
// alone.
func (a *Auditor) moveEarlierLocked() {
	base, name := filepath.Dir(a.path), filepath.Base(a.path)
	for _, earlier := range []string{name + ".1", name} {
		target, err := logfile.Resolve(base, earlier)
		if err != nil {
			log.Printf("旧操作记录 %s 无法迁移: %v", earlier, err)
			continue
		}
		info, err := os.Lstat(target)
		if err != nil {
			continue // none
		}
		data, err := os.ReadFile(target)
		if err != nil {
			log.Printf("读取旧操作记录 %s 失败: %v", earlier, err)
			continue
		}
		byDay := map[string][][]byte{}
		for _, line := range bytes.Split(data, []byte{'\n'}) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			var head struct {
				Time string `json:"time"`
			}
			_ = json.Unmarshal(line, &head)
			day := auditDay(head.Time, info.ModTime())
			byDay[day] = append(byDay[day], line)
		}
		days := make([]string, 0, len(byDay))
		for day := range byDay {
			days = append(days, day)
		}
		sort.Strings(days)
		for _, day := range days {
			if err := a.appendLocked(day, byDay[day]); err != nil {
				log.Printf("迁移旧操作记录 %s 失败，保留原文件: %v", earlier, err)
				return
			}
		}
		if err := os.Remove(target); err != nil {
			log.Printf("删除已迁移的旧操作记录 %s 失败: %v", earlier, err)
			return
		}
		log.Printf("旧操作记录 %s 已按日期移入 %s（最近 %d 天每天一个文件，更早的按月归档）", earlier, a.dir, auditKeepDays)
	}
}

// pruneLocked moves the daily files past the kept days into their months'
// zips. A file leaves only once its zip has been written; if that fails it
// stays, and the next day tries again.
func (a *Auditor) pruneLocked() {
	// A zip half written when the Server stopped is of no use.
	if stale, _ := filepath.Glob(filepath.Join(a.dir, ".audit-archive-*.tmp")); len(stale) > 0 {
		for _, path := range stale {
			_ = os.Remove(path)
		}
	}
	cutoff := auditCutoff(a.now())
	byMonth := map[string][]string{}
	for _, name := range a.dayFiles() {
		if day, _ := auditFileDay(name); day < cutoff {
			month := day[:len(auditMonthLayout)]
			byMonth[month] = append(byMonth[month], name)
		}
	}
	months := make([]string, 0, len(byMonth))
	for month := range byMonth {
		months = append(months, month)
	}
	sort.Strings(months)
	for _, month := range months {
		names := byMonth[month]
		if err := a.archiveLocked(month, names); err != nil {
			log.Printf("归档 %s 的操作记录失败，原文件保留，明天重试: %v", month, err)
			continue
		}
		a.archiveMu.Lock()
		for _, name := range names {
			if err := os.Remove(filepath.Join(a.dir, name)); err != nil {
				log.Printf("删除已归档的操作记录 %s 失败: %v", name, err)
			}
		}
		a.archiveMu.Unlock()
		log.Printf("已归档 %d 天的操作记录到 %s", len(names), auditArchiveName(month))
	}
}

// archiveLocked writes the month's zip anew: what it held, then the given
// daily files (replacing entries of the same name), and puts it in place
// only once complete.
func (a *Auditor) archiveLocked(month string, names []string) (err error) {
	target := filepath.Join(a.dir, auditArchiveName(month))
	if info, err := os.Lstat(target); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", target)
	}
	tmp, err := os.CreateTemp(a.dir, ".audit-archive-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	w := zip.NewWriter(tmp)
	adding := make(map[string]bool, len(names))
	for _, name := range names {
		adding[name] = true
	}
	if old, openErr := zip.OpenReader(target); openErr == nil {
		for _, f := range old.File {
			if adding[f.Name] {
				continue
			}
			if err = w.Copy(f); err != nil {
				old.Close()
				return fmt.Errorf("读取原归档失败: %w", err)
			}
		}
		old.Close()
	} else if !os.IsNotExist(openErr) {
		return fmt.Errorf("原归档无法读取，未改动: %w", openErr)
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	for _, name := range sorted {
		if err = addAuditFile(w, filepath.Join(a.dir, name), name); err != nil {
			return err
		}
	}
	if err = w.Close(); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	a.archiveMu.Lock()
	defer a.archiveMu.Unlock()
	return upgradebackup.Rename(tmp.Name(), target, auditRenameWindow)
}

func addAuditFile(w *zip.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	entry, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()})
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, f)
	return err
}

// dayFiles lists the regular daily files, newest first.
func (a *Auditor) dayFiles() []string {
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if _, ok := auditFileDay(entry.Name()); ok && entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names
}

// ReadLast 返回最近 n 条（新的在前），按需跨多天的文件读取。
func (a *Auditor) ReadLast(n int) []AuditEntry {
	if n <= 0 || n > 1000 {
		n = 200
	}
	a.mu.Lock()
	a.prepareLocked()
	a.mu.Unlock()
	out := make([]AuditEntry, 0, n)
	for _, name := range a.dayFiles() {
		a.archiveMu.RLock()
		lines, err := logfile.ReadLastLines(filepath.Join(a.dir, name), n-len(out))
		a.archiveMu.RUnlock()
		if err != nil {
			continue
		}
		for i := len(lines) - 1; i >= 0; i-- {
			var e AuditEntry
			if json.Unmarshal([]byte(lines[i]), &e) == nil && e.Time != "" {
				out = append(out, e)
			}
		}
		if len(out) >= n {
			break
		}
	}
	return out
}

// Clear removes every daily file, every monthly zip and any earlier
// audit.log. Nothing is removed if one of them is a symlink or not a regular
// file. Clear and Log share a mutex so a write cannot land between the two;
// a file being read is waited for.
func (a *Auditor) Clear() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prepareLocked()
	base, name := filepath.Dir(a.path), filepath.Base(a.path)
	var targets []string
	for _, earlier := range []string{name, name + ".1"} {
		target, err := logfile.Resolve(base, earlier)
		if err != nil {
			return err
		}
		targets = append(targets, target)
	}
	entries, err := os.ReadDir(a.dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		_, day := auditFileDay(entry.Name())
		_, month := auditArchiveMonth(entry.Name())
		if !day && !month {
			continue
		}
		target, err := logfile.Resolve(a.dir, entry.Name())
		if err != nil {
			return err
		}
		targets = append(targets, target)
	}
	a.archiveMu.Lock()
	defer a.archiveMu.Unlock()
	for _, target := range targets {
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
