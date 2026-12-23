package agent

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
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
	// The download takes as long as the link does; from then on, until the
	// settings point to the new program, nothing else may start or stop one.
	locked := false
	lock := func() { c.nginxOpMu.Lock(); locked = true }
	defer func() {
		if locked {
			c.nginxOpMu.Unlock()
		}
	}()
	extracted := 0
	if p.Extract {
		p.StripTop = true
		out, err := c.downloadThenExtract(p, dir, true, lock, downloaders...)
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
		lock()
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
	cfg := NginxConfig{Type: kind, Bin: program, AutoRestart: p.AutoRestart}
	if kind == "nginx" {
		cfg.Prefix = dir
	} else {
		cfg.ConfFile = filepath.Join(dir, "crest.yml")
	}
	out, err := c.nginxSetLocked(cfg)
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

// nginxConsoleLimit is how much of a failed start's output is reported.
const nginxConsoleLimit = 64 << 10

var errUnsafeConsoleLog = errors.New("不是普通文件（可能是符号链接），已拒绝写入；请删除或移走它后重试")

// openNginxConsole opens the file the proxy writes its output to. The program
// gets the file itself, not a pipe the Agent reads: a pipe breaks when the
// Agent exits for an upgrade, and the next line Crest printed killed it with
// SIGPIPE. The file is in the directory the page lists logs from; a system
// nginx without a prefix, or a directory the Agent cannot write to, uses the
// Agent's own logs directory.
//
// Crest writes and rotates log/console.log itself, and prints the same lines
// to stderr, so its output goes to log/stdio.log. In console.log every line
// would be there twice; on Windows the handles Crest inherits would keep it
// from renaming the file, and elsewhere its output would go on into the
// renamed one. stdio.log also has what only reaches stderr, such as a Go
// runtime panic.
func (c *Connector) openNginxConsole(ng NginxConfig) (*os.File, error) {
	dir, name := "", "console.log"
	if ng.Type == "crest" {
		name = "stdio.log"
		if binDir := filepath.Dir(ng.Bin); binDir != "." && binDir != "" {
			dir = filepath.Join(binDir, "log")
		}
	} else if info, err := os.Stat(ng.Prefix); ng.Prefix != "" && err == nil && info.IsDir() {
		// A prefix that is not there is a wrong setting, not one to create.
		dir = filepath.Join(ng.Prefix, "logs")
	}
	if dir != "" {
		f, err := openConsoleLog(dir, name)
		if err == nil || errors.Is(err, errUnsafeConsoleLog) {
			return f, err
		}
		log.Printf("反向代理的输出无法写入 %s，改用 Agent 日志目录: %v", filepath.Join(dir, name), err)
	}
	return openConsoleLog(c.paths.LogsDir(), "nginx-console.log")
}

// openConsoleLog opens dir/name for appending, and rotates it first when it
// has grown past the size service logs rotate at. A link or special file in
// its place is refused: the Agent often runs as root, and would write through
// it.
func openConsoleLog(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s %w", path, errUnsafeConsoleLog)
		}
		if info.Size() > maxLogSize {
			_ = os.Remove(path + ".1")
			_ = os.Rename(path, path+".1")
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	// It may have been swapped for a link since it was checked.
	opened, openedErr := f.Stat()
	current, currentErr := os.Lstat(path)
	if openedErr != nil || currentErr != nil || !current.Mode().IsRegular() || !os.SameFile(opened, current) {
		_ = f.Close()
		return nil, fmt.Errorf("%s %w", path, errUnsafeConsoleLog)
	}
	return f, nil
}

// nginxConsoleOutput returns what was written to the console log from offset
// on, for a start that ended at once.
func nginxConsoleOutput(path string, offset int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	out, err := io.ReadAll(io.NewSectionReader(f, offset, nginxConsoleLimit))
	if err != nil {
		return ""
	}
	if len(out) == nginxConsoleLimit {
		// The limit may fall inside a character, which alone does not make
		// the rest GBK.
		for cut := out; len(out)-len(cut) < utf8.UTFMax; cut = cut[:len(cut)-1] {
			if utf8.Valid(cut) {
				out = cut
				break
			}
		}
	}
	if !utf8.Valid(out) {
		if decoded, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), out); err == nil {
			out = decoded
		}
	}
	return strings.TrimSpace(string(out))
}
