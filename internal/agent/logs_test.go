package agent

import (
	"jarpilot/internal/logfile"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func gbk(t *testing.T, s string) string {
	t.Helper()
	b, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDecodeLogLinesAuto(t *testing.T) {
	lines := []string{
		"pure ascii line",
		"UTF-8 中文行",
		gbk(t, "GBK 编码行"),
	}
	logfile.Decode(lines, "auto")
	if lines[1] != "UTF-8 中文行" {
		t.Errorf("UTF-8 行被误转: %q", lines[1])
	}
	if lines[2] != "GBK 编码行" {
		t.Errorf("GBK 行未转码: %q", lines[2])
	}
}

func TestDecodeLogLinesUTF8Passthrough(t *testing.T) {
	g := gbk(t, "不转码")
	lines := []string{g}
	logfile.Decode(lines, "utf-8")
	if lines[0] != g {
		t.Error("utf-8 模式不应改动内容")
	}
}

func TestReadLastLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(p, []byte("l1\nl2\nl3\nl4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := logfile.ReadLastLines(p, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "l3" || got[1] != "l4" {
		t.Errorf("ReadLastLines = %v", got)
	}
	if _, err := logfile.ReadLastLines(filepath.Join(t.TempDir(), "none"), 5); err != nil {
		t.Errorf("文件不存在应返回空而非错误: %v", err)
	}
}
