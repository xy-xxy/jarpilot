package agent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

type archiveTestEntry struct {
	name, content, link string
	kind                byte
}

func makePathTestTar(t *testing.T, entries []archiveTestEntry) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test.tar.gz")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		kind := e.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: kind, Mode: 0o755, Linkname: e.link}
		if kind == tar.TypeReg {
			hdr.Size = int64(len(e.content))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	for _, close := range []func() error{tw.Close, gz.Close, f.Close} {
		if err := close(); err != nil {
			t.Fatal(err)
		}
	}
	return file
}

func TestArchiveExtractionRejectsExistingSymlinkEscape(t *testing.T) {
	for _, format := range []string{"zip", "tgz"} {
		for _, directoryLink := range []bool{true, false} {
			t.Run(format+map[bool]string{true: "/parent", false: "/file"}[directoryLink], func(t *testing.T) {
				root, outside := t.TempDir(), t.TempDir()
				secret := filepath.Join(outside, "secret")
				if err := os.WriteFile(secret, []byte("unchanged"), 0o600); err != nil {
					t.Fatal(err)
				}
				rel := "secret"
				if directoryLink {
					makePathTestSymlink(t, outside, filepath.Join(root, "escape"))
					rel = "escape/secret"
				} else {
					makePathTestSymlink(t, secret, filepath.Join(root, rel))
				}
				var err error
				if format == "zip" {
					_, err = extractZip(makeZip(t, map[string]string{rel: "changed"}), root, false)
				} else {
					err = extractTarGz(makePathTestTar(t, []archiveTestEntry{{name: "jdk/" + rel, content: "changed"}}), root)
				}
				if err == nil {
					t.Fatal("archive extraction accepted existing escaping symlink")
				}
				if data, err := os.ReadFile(secret); err != nil || string(data) != "unchanged" {
					t.Fatalf("outside file changed: %q, %v", data, err)
				}
			})
		}
	}
}

func TestExtractTarCommonTopAndMixedRoots(t *testing.T) {
	for _, tt := range []struct {
		name    string
		entries []archiveTestEntry
		want    []string
	}{
		{"common", []archiveTestEntry{{name: "jdk", kind: tar.TypeDir}, {name: "jdk/bin/java", content: "java"}, {name: "jdk/release", content: "release"}}, []string{"bin/java", "release"}},
		{"mixed", []archiveTestEntry{{name: "jdk/bin/java", content: "java"}, {name: "other/readme", content: "readme"}}, []string{"jdk/bin/java", "other/readme"}},
		{"single root file", []archiveTestEntry{{name: "release", content: "release"}}, []string{"release"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if err := extractTarGz(makePathTestTar(t, tt.entries), root); err != nil {
				t.Fatal(err)
			}
			for _, rel := range tt.want {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
					t.Errorf("missing extracted file %q: %v", rel, err)
				}
			}
		})
	}
	root := t.TempDir()
	if n, err := extractZip(makeZip(t, map[string]string{"release": "release"}), root, true); err != nil || n != 1 {
		t.Fatalf("single root ZIP file was stripped: count=%d error=%v", n, err)
	}
}

func TestExtractTarRejectsUnsafePathsAndLinks(t *testing.T) {
	entries := []archiveTestEntry{
		{name: "jdk/bin/java", content: "java"},
		{name: "jdk/bin/java-link", kind: tar.TypeSymlink, link: "java"},
		{name: "../outside", content: "bad"},
		{name: "jdk/../outside", content: "bad"},
		{name: `jdk\outside`, content: "bad"},
		{name: "C:/outside", content: "bad"},
		{name: "jdk/NUL", content: "bad"},
		{name: "jdk/file:stream", content: "bad"},
		{name: "jdk/bad-link", kind: tar.TypeSymlink, link: "../../outside"},
		{name: "jdk/drive-link", kind: tar.TypeSymlink, link: "C:/outside"},
		{name: "jdk/absolute-link", kind: tar.TypeSymlink, link: "/outside"},
	}
	root := t.TempDir()
	// Probe symlink support before extracting the legitimate JDK link.
	makePathTestSymlink(t, "missing", filepath.Join(t.TempDir(), "probe"))
	if err := extractTarGz(makePathTestTar(t, entries), root); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "bin", "java-link")); err != nil || string(data) != "java" {
		t.Fatalf("legitimate relative JDK symlink failed: %q, %v", data, err)
	}
	for _, rel := range []string{"bad-link", "drive-link", "absolute-link", "NUL", "file:stream", "outside"} {
		if _, err := os.Lstat(filepath.Join(root, rel)); !os.IsNotExist(err) {
			t.Errorf("unsafe entry %q was extracted, err=%v", rel, err)
		}
	}
}

func TestExtractZipSkipsSymlinkEntries(t *testing.T) {
	src := filepath.Join(t.TempDir(), "links.zip")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	h := &zip.FileHeader{Name: "escape"}
	h.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("/outside")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if n, err := extractZip(src, root, false); err != nil || n != 0 {
		t.Fatalf("ZIP symlink count=%d, error=%v", n, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "escape")); !os.IsNotExist(err) {
		t.Fatalf("ZIP symlink was extracted: %v", err)
	}
}
