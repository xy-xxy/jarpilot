package server

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func auditAt(t *testing.T, now string) (*Auditor, *time.Time, string) {
	t.Helper()
	base := t.TempDir()
	clock, err := time.ParseInLocation("2006-01-02 15:04:05", now, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuditor(filepath.Join(base, "audit.log"))
	a.now = func() time.Time { return clock }
	return a, &clock, base
}

func auditPaths(entries []AuditEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Path)
	}
	return out
}

// Each day has its own file; reading the latest entries crosses days.
func TestAuditWritesOneFileADay(t *testing.T) {
	a, clock, base := auditAt(t, "2026-11-26 23:59:58")
	a.write(AuditEntry{Time: "2026-11-26 23:59:58", Path: "/api/a"})
	a.write(AuditEntry{Time: "2026-11-26 23:59:59", Path: "/api/b"})
	*clock = clock.Add(2 * time.Second)
	a.write(AuditEntry{Time: "2026-11-27 00:00:00", Path: "/api/c"})
	if got := a.dayFiles(); !reflect.DeepEqual(got, []string{"audit-2026-11-27.log", "audit-2026-11-26.log"}) {
		t.Fatalf("files: %v", got)
	}
	if got := auditPaths(a.ReadLast(2)); !reflect.DeepEqual(got, []string{"/api/c", "/api/b"}) {
		t.Fatalf("last two: %v", got)
	}
	if got := auditPaths(a.ReadLast(10)); !reflect.DeepEqual(got, []string{"/api/c", "/api/b", "/api/a"}) {
		t.Fatalf("all: %v", got)
	}
	info, err := os.Stat(filepath.Join(base, "audit", "audit-2026-11-27.log"))
	if err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("daily file: %v %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(base, "audit.log")); !os.IsNotExist(err) {
		t.Fatalf("audit.log still written: %v", err)
	}
}

func zipEntries(t *testing.T, path string) map[string]string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer r.Close()
	out := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(data)
	}
	return out
}

// The last 30 days stay as daily files, today included; on the first write of
// a day, older files go into a zip a month, which is kept. Other files in the
// directory are left alone.
func TestAuditArchivesDaysPastThirty(t *testing.T) {
	a, clock, base := auditAt(t, "2026-11-27 08:00:00")
	dir := filepath.Join(base, "audit")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"audit-2026-10-28.log", "audit-2026-10-29.log", "audit-2026-09-01.log", "notes.txt", "audit-latest.log", ".audit-archive-1.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a.write(AuditEntry{Time: "2026-11-27 08:00:00", Path: "/api/today"})
	if got := a.dayFiles(); !reflect.DeepEqual(got, []string{"audit-2026-11-27.log", "audit-2026-10-29.log"}) {
		t.Fatalf("after the first write of 11-27: %v", got)
	}
	if got := zipEntries(t, filepath.Join(dir, "audit-2026-10.zip")); !reflect.DeepEqual(got, map[string]string{"audit-2026-10-28.log": "audit-2026-10-28.log\n"}) {
		t.Fatalf("October: %v", got)
	}
	if got := zipEntries(t, filepath.Join(dir, "audit-2026-09.zip")); !reflect.DeepEqual(got, map[string]string{"audit-2026-09-01.log": "audit-2026-09-01.log\n"}) {
		t.Fatalf("September: %v", got)
	}
	for _, name := range []string{"notes.txt", "audit-latest.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s removed: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".audit-archive-1.tmp")); !os.IsNotExist(err) {
		t.Fatalf("stale temporary zip kept: %v", err)
	}
	// A day later the oldest kept day joins its month's zip.
	*clock = clock.AddDate(0, 0, 1)
	a.write(AuditEntry{Time: "2026-11-28 08:00:00", Path: "/api/tomorrow"})
	if got := a.dayFiles(); !reflect.DeepEqual(got, []string{"audit-2026-11-28.log", "audit-2026-11-27.log"}) {
		t.Fatalf("after the first write of 11-28: %v", got)
	}
	if got := zipEntries(t, filepath.Join(dir, "audit-2026-10.zip")); !reflect.DeepEqual(got, map[string]string{"audit-2026-10-28.log": "audit-2026-10-28.log\n", "audit-2026-10-29.log": "audit-2026-10-29.log\n"}) {
		t.Fatalf("October after a day: %v", got)
	}
	// Reading the latest entries does not reach into the zips.
	if got := auditPaths(a.ReadLast(10)); !reflect.DeepEqual(got, []string{"/api/tomorrow", "/api/today"}) {
		t.Fatalf("latest: %v", got)
	}
}

// A day file stays until its zip is written: here the zip's name is taken by
// a directory, then freed.
func TestAuditKeepsDayFilesWhenArchivingFails(t *testing.T) {
	a, clock, base := auditAt(t, "2026-11-27 08:00:00")
	dir := filepath.Join(base, "audit")
	if err := os.MkdirAll(filepath.Join(dir, "audit-2026-10.zip"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "audit-2026-10-01.log"), []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.write(AuditEntry{Time: "2026-11-27 08:00:00", Path: "/api/today"})
	if data, err := os.ReadFile(filepath.Join(dir, "audit-2026-10-01.log")); err != nil || string(data) != "kept\n" {
		t.Fatalf("day file lost when archiving failed: %q %v", data, err)
	}
	if stale, _ := filepath.Glob(filepath.Join(dir, ".audit-archive-*.tmp")); len(stale) != 0 {
		t.Fatalf("temporary zip left: %v", stale)
	}
	if err := os.Remove(filepath.Join(dir, "audit-2026-10.zip")); err != nil {
		t.Fatal(err)
	}
	*clock = clock.AddDate(0, 0, 1)
	a.write(AuditEntry{Time: "2026-11-28 08:00:00", Path: "/api/tomorrow"})
	if got := zipEntries(t, filepath.Join(dir, "audit-2026-10.zip")); got["audit-2026-10-01.log"] != "kept\n" {
		t.Fatalf("not archived the next day: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "audit-2026-10-01.log")); !os.IsNotExist(err) {
		t.Fatalf("archived day file kept: %v", err)
	}
}

// The audit.log and audit.log.1 of earlier versions are split by day into
// the daily files, oldest first, and removed; days past 30 go on into their
// months' zips, and a line without a time goes to its file's day.
func TestAuditMovesEarlierFileIntoDays(t *testing.T) {
	a, _, base := auditAt(t, "2026-11-27 09:00:00")
	rotated := strings.Join([]string{
		`{"time":"2026-09-01 10:00:00","path":"/api/too-old"}`,
		`{"time":"2026-11-25 10:00:00","path":"/api/25-a"}`,
		`{"time":"2026-11-26 10:00:00","path":"/api/26-a"}`,
	}, "\n") + "\n"
	current := strings.Join([]string{
		`{"time":"2026-11-26 11:00:00","path":"/api/26-b"}`,
		`not json`,
		`{"time":"2026-11-27 08:00:00","path":"/api/27-a"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(base, "audit.log.1"), []byte(rotated), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "audit.log"), []byte(current), 0o644); err != nil {
		t.Fatal(err)
	}
	modified := time.Date(2026, 11, 27, 8, 30, 0, 0, time.Local)
	if err := os.Chtimes(filepath.Join(base, "audit.log"), modified, modified); err != nil {
		t.Fatal(err)
	}
	if got := auditPaths(a.ReadLast(10)); !reflect.DeepEqual(got, []string{"/api/27-a", "/api/26-b", "/api/26-a", "/api/25-a"}) {
		t.Fatalf("moved entries: %v", got)
	}
	for _, name := range []string{"audit.log", "audit.log.1"} {
		if _, err := os.Stat(filepath.Join(base, name)); !os.IsNotExist(err) {
			t.Fatalf("%s kept: %v", name, err)
		}
	}
	if got := a.dayFiles(); !reflect.DeepEqual(got, []string{"audit-2026-11-27.log", "audit-2026-11-26.log", "audit-2026-11-25.log"}) {
		t.Fatalf("files: %v", got)
	}
	if got := zipEntries(t, filepath.Join(base, "audit", "audit-2026-09.zip")); got["audit-2026-09-01.log"] != `{"time":"2026-09-01 10:00:00","path":"/api/too-old"}`+"\n" {
		t.Fatalf("old entry not archived: %v", got)
	}
	data, _ := os.ReadFile(filepath.Join(base, "audit", "audit-2026-11-27.log"))
	if string(data) != "not json\n"+`{"time":"2026-11-27 08:00:00","path":"/api/27-a"}`+"\n" {
		t.Fatalf("today's file: %q", data)
	}
	// New entries follow the moved ones.
	a.write(AuditEntry{Time: "2026-11-27 09:00:00", Path: "/api/27-b"})
	if got := auditPaths(a.ReadLast(2)); !reflect.DeepEqual(got, []string{"/api/27-b", "/api/27-a"}) {
		t.Fatalf("after a new entry: %v", got)
	}
}
