package agent

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func makeZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return path
}

func TestExtractZipStripTop(t *testing.T) {
	src := makeZip(t, map[string]string{
		"jdk-17/bin/java":  "java",
		"jdk-17/release":   "rel",
		"jdk-17/lib/a.txt": "a",
	})
	dest := t.TempDir()
	n, err := extractZip(src, dest, true)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("count = %d, want 3", n)
	}
	if _, err := os.Stat(filepath.Join(dest, "bin", "java")); err != nil {
		t.Fatalf("顶层目录未剥离: %v", err)
	}
}

func TestExtractZipNoStrip(t *testing.T) {
	// 所有文件都在 assets/ 下：不剥离模式必须保留 assets 层
	src := makeZip(t, map[string]string{
		"assets/app.js":   "js",
		"assets/main.css": "css",
	})
	dest := t.TempDir()
	if _, err := extractZip(src, dest, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "assets", "app.js")); err != nil {
		t.Fatalf("不剥离模式误删了目录层级: %v", err)
	}
}

func TestExtractZipRejectsTraversal(t *testing.T) {
	src := makeZip(t, map[string]string{
		"ok.txt":        "ok",
		"../evil.txt":   "evil",
		"/abs.txt":      "abs",
		"a/../../b.txt": "evil2",
	})
	dest := t.TempDir()
	n, err := extractZip(src, dest, false)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("count = %d, want 1（越界条目应被跳过）", n)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "evil.txt")); err == nil {
		t.Fatal("路径穿越写出了目标目录")
	}
}

func TestArchiveTop(t *testing.T) {
	cases := []struct {
		names []string
		want  string
	}{
		{[]string{"jdk/bin/java", "jdk/release"}, "jdk"},
		{[]string{"a/x", "b/y"}, ""},
		{[]string{"index.html", "assets/app.js"}, ""},
	}
	for _, c := range cases {
		if got := archiveTop(c.names); got != c.want {
			t.Errorf("archiveTop(%v) = %q, want %q", c.names, got, c.want)
		}
	}
}
