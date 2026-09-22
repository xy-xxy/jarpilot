package agent

import (
	"os"
	"path/filepath"
	"strings"
)

// cleanupTempFiles 启动时清理异常退出遗留的临时文件（下载/解压半成品）
func cleanupTempFiles(p Paths) {
	for _, dir := range []string{p.JDKDir(), p.AppsDir()} {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			n := e.Name()
			if strings.HasSuffix(n, ".jptmp") ||
				strings.HasPrefix(n, ".dl-") || strings.HasPrefix(n, ".tmp-") {
				_ = os.RemoveAll(filepath.Join(dir, n))
			}
		}
	}
}
