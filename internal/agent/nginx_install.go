package agent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"jarpilot/internal/proto"
)

// nginxInstall puts nginx or Crest from an uploaded package into an install
// directory and sets the proxy's paths to it: the official nginx zip
// (nginx-1.26.2/… inside, the folder dropped), or a single program such as
// crest.exe. A directory that already has files is written into only when
// the user confirmed it; a directory made for an install that failed is
// removed again.
func (c *Connector) nginxInstall(p proto.PutFilePayload, downloaders ...fileDownloader) (map[string]any, error) {
	kind := strings.TrimSpace(p.ProxyType)
	if kind == "" {
		kind = "nginx"
	}
	if kind != "nginx" && kind != "crest" {
		return nil, fmt.Errorf("未知反向代理类型 %q", kind)
	}
	dir := filepath.Clean(strings.TrimSpace(p.Path))
	if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
		return nil, fmt.Errorf("安装目录要填完整路径，且不能是磁盘根目录，如 D:\\nginx 或 /opt/nginx")
	}
	program := filepath.Join(dir, kind+exeSuffix())
	fresh := true
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return nil, fmt.Errorf("%s 已存在且不是文件夹", dir)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			if !p.Overwrite {
				return map[string]any{"result": "not_empty", "path": dir, "entries": len(entries)}, nil
			}
			fresh = false
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建安装目录失败: %w", err)
	}
	fail := func(err error) (map[string]any, error) {
		if fresh {
			_ = os.RemoveAll(dir)
		}
		return nil, err
	}
	extracted := 0
	if p.Extract {
		p.StripTop = true
		out, err := c.downloadAndExtract(p, dir, true, downloaders...)
		if err != nil {
			return fail(err)
		}
		extracted, _ = out["extracted"].(int)
	} else {
		tmp := program + ".jptmp"
		if err := c.downloadPayload(p.FileID, tmp, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
			_ = os.Remove(tmp)
			return fail(err)
		}
		if err := os.Rename(tmp, program); err != nil {
			_ = os.Remove(tmp)
			return fail(fmt.Errorf("写入 %s 失败（程序正在运行时请先停止）: %w", program, err))
		}
		_ = os.Chmod(program, 0o755)
		extracted = 1
	}
	if info, err := os.Stat(program); err != nil || info.IsDir() {
		hint := "请上传 nginx 官方 Windows 版 zip（nginx.org 下载的 nginx-版本号.zip）"
		if kind == "crest" {
			hint = "请上传 " + kind + exeSuffix() + " 程序文件，或包含它的 zip"
		} else if exeSuffix() == "" {
			hint = "请上传包含 nginx 程序的 zip；Linux 上一般用系统软件包安装 nginx，再选“使用机器上已有的”"
		}
		return fail(fmt.Errorf("安装包里没有 %s：%s", kind+exeSuffix(), hint))
	}
	cfg := NginxConfig{Type: kind, Bin: program}
	if kind == "nginx" {
		cfg.Prefix = dir
	} else {
		cfg.ConfFile = filepath.Join(dir, "crest.yml")
	}
	out, err := c.NginxSet(cfg)
	if err != nil {
		return nil, err
	}
	out["result"], out["installed"], out["extracted"] = "installed", program, extracted
	return out, nil
}

// nginxStartSettle is how long a start waits to see whether the program
// stops at once. nginx on Linux and macOS hands over to its master process
// and its launcher exits; nginx on Windows and Crest keep running in the
// foreground.
var nginxStartSettle = 3 * time.Second

// lockedBuffer collects a process's output while it may still be writing.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() > 64<<10 {
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *lockedBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.buf.Bytes()
	if !utf8.Valid(out) {
		if decoded, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), out); err == nil {
			out = decoded
		}
	}
	return strings.TrimSpace(string(out))
}
