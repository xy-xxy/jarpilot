package agent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withArchiveLimits(t *testing.T, entries int, bytes int64) {
	t.Helper()
	oldEntries, oldBytes := archiveEntryLimit, archiveByteLimit
	archiveEntryLimit, archiveByteLimit = entries, bytes
	t.Cleanup(func() { archiveEntryLimit, archiveByteLimit = oldEntries, oldBytes })
}

func writeTestZip(t *testing.T, files map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for name, data := range files {
		entry, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		entry.Write(data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return path
}

func writeTestTarGz(t *testing.T, files map[string][]byte) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg})
		tw.Write(data)
	}
	tw.Close()
	gz.Close()
	path := filepath.Join(t.TempDir(), "test.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractRejectsArchivesOverByteLimit(t *testing.T) {
	withArchiveLimits(t, 100, 1<<20)
	// Highly compressible: tiny on disk, larger than the limit once expanded.
	files := map[string][]byte{"pkg/a.bin": make([]byte, 700<<10), "pkg/b.bin": make([]byte, 700<<10)}
	if _, err := extractZip(writeTestZip(t, files), t.TempDir(), true); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("zip over byte limit: err = %v", err)
	}
	if err := extractTarGz(writeTestTarGz(t, files), t.TempDir()); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("tar.gz over byte limit: err = %v", err)
	}
}

func TestExtractRejectsArchivesOverEntryLimit(t *testing.T) {
	withArchiveLimits(t, 3, 1<<20)
	files := map[string][]byte{"a": nil, "b": nil, "c": nil, "d": nil}
	if _, err := extractZip(writeTestZip(t, files), t.TempDir(), false); err == nil || !strings.Contains(err.Error(), "条目") {
		t.Fatalf("zip over entry limit: err = %v", err)
	}
	if err := extractTarGz(writeTestTarGz(t, files), t.TempDir()); err == nil || !strings.Contains(err.Error(), "条目") {
		t.Fatalf("tar.gz over entry limit: err = %v", err)
	}
}

func TestExtractWithinLimitsStillWorks(t *testing.T) {
	withArchiveLimits(t, 10, 1<<20)
	files := map[string][]byte{"jdk/bin/java": []byte("java"), "jdk/release": []byte("JAVA_VERSION=17")}
	dest := t.TempDir()
	if n, err := extractZip(writeTestZip(t, files), dest, true); err != nil || n != 2 {
		t.Fatalf("extractZip = %d, %v", n, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "release")); string(got) != "JAVA_VERSION=17" {
		t.Fatalf("stripped top-level content = %q", got)
	}
	dest = t.TempDir()
	if err := extractTarGz(writeTestTarGz(t, files), dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "bin", "java")); string(got) != "java" {
		t.Fatalf("tar content = %q", got)
	}
}
