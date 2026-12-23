package server

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/logfile"
)

// A search of the whole operation record reads every daily file and monthly
// zip its dates touch, newest day first and one day at a time. It holds the
// Auditor's lock only while the files are put in order, so that operations go
// on being recorded meanwhile, and archiveMu while a day is read, so that
// clearing and archiving wait for that day at most.

const (
	auditTimeLayout      = "2006-01-02 15:04:05"
	auditSearchLimit     = 2000 // entries returned unless the request says less or more
	auditSearchMaxLimit  = 5000
	auditSearchMaxBytes  = 32 << 20  // of the entries returned: long SQL adds up
	auditArchiveDayLimit = 128 << 20 // unpacked from a zip for one day
	auditLastDay         = "9999-12-31"
)

// auditSearch is what to look for. from and to are "2006-01-02 15:04:05" in
// this machine's time, as the entries are written, or empty.
type auditSearch struct {
	from, to string
	limit    int
	// visible reports whether the account may see the operations on a path.
	visible func(path string) bool
	// detail says the account may read commands and what requests carried. For
	// any other they are gone before match sees the entry, so that searching
	// cannot find out what they hold.
	detail bool
	match  func(AuditEntry) bool // nil matches all
}

type auditSearchResult struct {
	Entries     []AuditEntry `json:"entries"`
	Full        bool         `json:"full"`
	Total       int          `json:"total"`
	Truncated   bool         `json:"truncated"`
	Limit       int          `json:"limit"`
	ScannedDays int          `json:"scanned_days"`
}

// auditSearchOf reads the parameters of GET /api/audit; ok is false when none
// of them asks for a search and the latest entries are meant.
func auditSearchOf(values url.Values) (s auditSearch, keyword string, ok bool, err error) {
	all := values.Get("all")
	from, to := strings.TrimSpace(values.Get("from")), strings.TrimSpace(values.Get("to"))
	keyword = strings.TrimSpace(values.Get("q"))
	if all != "1" && !strings.EqualFold(all, "true") && from == "" && to == "" && keyword == "" {
		return s, "", false, nil
	}
	if s.from, err = auditSearchTime(from, ":00", " 00:00:00"); err != nil {
		return s, "", true, errors.New("开始时间格式无效")
	}
	if s.to, err = auditSearchTime(to, ":59", " 23:59:59"); err != nil {
		return s, "", true, errors.New("结束时间格式无效")
	}
	if s.from != "" && s.to != "" && s.from > s.to {
		return s, "", true, errors.New("开始时间不能晚于结束时间")
	}
	s.limit, _ = strconv.Atoi(values.Get("limit"))
	if s.limit <= 0 {
		s.limit = auditSearchLimit
	} else if s.limit > auditSearchMaxLimit {
		s.limit = auditSearchMaxLimit
	}
	return s, keyword, true, nil
}

// auditSearchTime completes a date, or a date and time, to the second. The
// entries name wall-clock times without a zone, so it is not placed in one:
// that would move an hour which daylight saving skips.
func auditSearchTime(value, seconds, clock string) (string, error) {
	if value == "" {
		return "", nil
	}
	value = strings.Replace(value, "T", " ", 1)
	switch len(value) {
	case len("2006-01-02"):
		value += clock
	case len("2006-01-02 15:04"):
		value += seconds
	}
	t, err := time.Parse(auditTimeLayout, value)
	if err != nil {
		return "", err
	}
	return t.Format(auditTimeLayout), nil
}

// auditNextDay is the day after, or the day itself where dates end.
func auditNextDay(day string) string {
	t, err := time.Parse(auditDayLayout, day)
	if err != nil {
		return day
	}
	if next := t.AddDate(0, 0, 1).Format(auditDayLayout); next > day {
		return next
	}
	return day
}

// Search finds the entries that match, newest first. A streamed command is
// one entry, its start, with how it ended; only its start has to lie between
// the times asked for. The only error is that ctx ended.
func (a *Auditor) Search(ctx context.Context, s auditSearch) (auditSearchResult, error) {
	result := auditSearchResult{Entries: []AuditEntry{}, Full: true, Limit: s.limit}
	a.mu.Lock()
	a.prepareLocked()
	a.mu.Unlock()

	fromDay, toDay := "", auditLastDay
	if s.from != "" {
		fromDay = s.from[:len(auditDayLayout)]
	}
	if s.to != "" {
		toDay = s.to[:len(auditDayLayout)]
	}
	// A command started late on the last day may have ended on the next.
	endDay := auditNextDay(toDay)

	ends := auditEnds{}
	size := 0
	for _, day := range a.searchDays(fromDay, endDay) {
		var entries []AuditEntry
		read, err := a.readDay(ctx, day, func(e AuditEntry) {
			if e.Method != "END" && (e.Time < s.from || s.to != "" && e.Time > s.to) || !s.visible(e.Path) {
				return
			}
			entries = append(entries, e)
		})
		if err != nil {
			return result, err
		}
		if read && day <= toDay {
			result.ScannedDays++
		}
		sortAuditNewestFirst(entries)
		ends.forgetAfter(auditNextDay(day))
		for _, e := range entries {
			if e.Method == "END" {
				ends.add(e)
				continue
			}
			e = ends.join(e)
			if !s.detail {
				e = e.withoutDetail()
			}
			if s.match != nil && !s.match(e) {
				continue
			}
			result.Total++
			if len(result.Entries) < s.limit && (size < auditSearchMaxBytes || len(result.Entries) == 0) {
				result.Entries = append(result.Entries, e)
				size += len(e.Command) + len(e.Result) + len(e.Query) + len(e.Request) + 256
			} else {
				size = auditSearchMaxBytes // no older entry follows a left out one
			}
		}
	}
	result.Truncated = result.Total > len(result.Entries)
	return result, nil
}

// sortAuditNewestFirst puts the entries of a day, which come as written, in
// order. A short command's end can be written before its start, within the
// same second: ends go first, so that each is known when its start comes.
func sortAuditNewestFirst(entries []AuditEntry) {
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Time != entries[j].Time {
			return entries[i].Time > entries[j].Time
		}
		return entries[i].Method == "END" && entries[j].Method != "END"
	})
}

// auditCommandKey is what the start of a streamed command and its end share:
// the command's id or, before starts carried it, the command itself.
type auditCommandKey struct{ node, kind, id, command, username string }

// auditStreams reports whether a request starts what goes on after it and
// gets an "END" entry later: a streamed command or an installation.
func auditStreams(e AuditEntry) bool {
	_, ok := auditCommandKeyOf(e)
	return ok && e.Method == http.MethodPost && e.CommandID != ""
}

// auditEnds are the ends of streamed commands whose starts are yet to come,
// newest first.
type auditEnds map[auditCommandKey][]AuditEntry

func auditCommandKeyOf(e AuditEntry) (auditCommandKey, bool) {
	parts := strings.Split(strings.TrimPrefix(e.Path, "/api/nodes/"), "/")
	if !strings.HasPrefix(e.Path, "/api/nodes/") || len(parts) < 2 {
		return auditCommandKey{}, false
	}
	key := auditCommandKey{node: parts[0], kind: parts[1], id: e.CommandID}
	action := strings.Join(parts[2:], "/")
	switch parts[1] {
	case "terminal":
		// The end names the command in its path: …/terminal/{id}.
		if e.Method != "END" && action != "start" && action != "" {
			return key, false
		}
	case "system-packages":
		// The preflight and the cancellation of a batch carry its id too.
		if action != "install" {
			return key, false
		}
	default:
		return key, false
	}
	if key.id == "" {
		key.command, key.username = e.Command, e.Username
	}
	return key, true
}

func (ends auditEnds) add(e AuditEntry) {
	if key, ok := auditCommandKeyOf(e); ok && e.Exit != nil {
		ends[key] = append(ends[key], e)
	}
}

// join adds to a start how its command ended, when that is known. Of several
// ends, which only commands recorded without an id have, the start takes the
// nearest: a later one belongs to another run, or to one whose start is missing.
func (ends auditEnds) join(e AuditEntry) AuditEntry {
	// A command run in one request has its own end; a refused one never ran.
	if len(ends) == 0 || e.Method != http.MethodPost || e.Exit != nil || e.Status >= http.StatusBadRequest {
		return e
	}
	key, ok := auditCommandKeyOf(e)
	if !ok || len(ends[key]) == 0 {
		return e
	}
	last := len(ends[key]) - 1
	end := ends[key][last]
	if end.Time < e.Time {
		return e
	}
	if ends[key] = ends[key][:last]; last == 0 {
		delete(ends, key)
	}
	e.Exit, e.DurationMs, e.EndTime = end.Exit, end.DurationMs, end.Time
	if end.Result != "" {
		if e.Result != "" {
			e.Result += "；"
		}
		e.Result += end.Result
	}
	return e
}

// forgetAfter drops the ends past a day: commands run for an hour at most, so
// their starts are missing, and none may go to an unrelated older one.
func (ends auditEnds) forgetAfter(day string) {
	for key, list := range ends {
		for len(list) > 0 && list[0].Time[:len(auditDayLayout)] > day {
			list = list[1:]
		}
		if len(list) == 0 {
			delete(ends, key)
		} else {
			ends[key] = list
		}
	}
}

// searchDays lists the days recorded between two, newest first, whether in a
// daily file or in a zip.
func (a *Auditor) searchDays(from, to string) []string {
	found := map[string]bool{}
	add := func(day string) {
		if day >= from && day <= to {
			found[day] = true
		}
	}
	a.archiveMu.RLock()
	defer a.archiveMu.RUnlock()
	entries, err := os.ReadDir(a.dir)
	if err != nil && !os.IsNotExist(err) {
		log.Printf("读取操作记录文件夹失败: %v", err)
	}
	for _, entry := range entries {
		if day, ok := auditFileDay(entry.Name()); ok && entry.Type().IsRegular() {
			add(day)
			continue
		}
		month, ok := auditArchiveMonth(entry.Name())
		if !ok || from != "" && month < from[:len(auditMonthLayout)] || month > to[:len(auditMonthLayout)] {
			continue
		}
		archive, err := a.openArchive(month)
		if err != nil {
			log.Printf("操作记录归档 %s 无法读取，查询时跳过: %v", entry.Name(), err)
			continue
		}
		for _, f := range archive.File {
			if day, ok := auditArchiveDay(f); ok {
				add(day)
			}
		}
		archive.Close()
	}
	days := make([]string, 0, len(found))
	for day := range found {
		days = append(days, day)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	return days
}

func (a *Auditor) openArchive(month string) (*zip.ReadCloser, error) {
	target, err := logfile.Resolve(a.dir, auditArchiveName(month))
	if err != nil {
		return nil, err
	}
	return zip.OpenReader(target)
}

// auditArchiveDay is the day an item of a zip holds, or false when it is not
// one of the daily files put there.
func auditArchiveDay(f *zip.File) (string, bool) {
	if strings.ContainsAny(f.Name, `/\`) || !f.Mode().IsRegular() {
		return "", false
	}
	return auditFileDay(f.Name)
}

// readDay passes on the entries of a day as they were written. The daily file
// comes before a zip that holds the day too; when it is gone, it has just been
// archived. read is false when the day could not be read at all: that is
// logged, and the search goes on without it. Only an ended ctx is an error.
// each is called with archiveMu held, and so must not record anything.
func (a *Auditor) readDay(ctx context.Context, day string, each func(AuditEntry)) (read bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	a.archiveMu.RLock()
	defer a.archiveMu.RUnlock()
	name := auditFileName(day)
	target, err := logfile.Resolve(a.dir, name)
	if err == nil {
		var f *os.File
		if f, err = os.Open(target); err == nil {
			defer f.Close()
			return true, readAuditLines(ctx, name, f, each)
		}
	}
	if !os.IsNotExist(err) {
		log.Printf("操作记录 %s 无法读取，查询时跳过: %v", name, err)
		return false, nil
	}
	// Opened anew for each day, and so never for long: Windows cannot replace
	// a zip while it is open.
	archive, err := a.openArchive(day[:len(auditMonthLayout)])
	if err != nil {
		if !os.IsNotExist(err) { // else cleared meanwhile
			log.Printf("操作记录归档 %s 无法读取，查询时跳过: %v", auditArchiveName(day[:len(auditMonthLayout)]), err)
		}
		return false, nil
	}
	defer archive.Close()
	for _, f := range archive.File {
		if held, ok := auditArchiveDay(f); !ok || held != day {
			continue
		}
		data, err := f.Open()
		if err != nil {
			log.Printf("归档中的操作记录 %s 无法读取，查询时跳过: %v", name, err)
			return false, nil
		}
		defer data.Close()
		if f.UncompressedSize64 > auditArchiveDayLimit {
			log.Printf("归档中的操作记录 %s 超过 %d MiB，只查询前面的部分", name, auditArchiveDayLimit>>20)
		}
		return true, readAuditLines(ctx, name, io.LimitReader(data, auditArchiveDayLimit), each)
	}
	return false, nil
}

// readAuditLines reads one entry a line and passes over lines that are none.
func readAuditLines(ctx context.Context, name string, r io.Reader, each func(AuditEntry)) error {
	reader := bufio.NewReaderSize(r, 64<<10)
	for n := 1; ; n++ {
		if n%1000 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := reader.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var e AuditEntry
			if json.Unmarshal(line, &e) == nil && len(e.Time) >= len(auditDayLayout) {
				each(e)
			}
		}
		if err != nil {
			if err != io.EOF {
				log.Printf("操作记录 %s 没有读完: %v", name, err)
			}
			return nil
		}
	}
}

// searchAudit answers GET /api/audit with a search of everything recorded.
func (a *apiServer) searchAudit(w http.ResponseWriter, r *http.Request, s auditSearch, keyword string) {
	p := a.principalOf(r)
	s.visible = func(path string) bool { return a.canViewOperationPath(p, path) }
	s.detail = p.Role == "admin"
	if keyword != "" {
		text, want := a.newAuditText(p), strings.ToLower(keyword)
		s.match = func(e AuditEntry) bool { return strings.Contains(strings.ToLower(text.of(e)), want) }
	}
	result, err := a.audit.Search(r.Context(), s)
	if err != nil {
		return // whoever asked has gone
	}
	writeJSON(w, http.StatusOK, result)
}
