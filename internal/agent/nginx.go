package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"jarpilot/internal/logfile"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"jarpilot/internal/proto"
)

const (
	nginxExecTimeout = 20 * time.Second
	nginxMaxFiles    = 500
	nginxMaxDepth    = 3
)

func (c *Connector) nginxResolved() (NginxConfig, error) {
	ng := c.nginxCfg().Resolved()
	if ng.ConfDir == "" {
		return ng, fmt.Errorf("尚未配置反向代理（在面板「反向代理-管理」里设置路径）")
	}
	return ng, nil
}

func nginxBinaryDirectoryError(bin string) error {
	if strings.HasSuffix(bin, "/") || strings.HasSuffix(bin, "\\") {
		return fmt.Errorf("可执行文件路径 %q 是目录；请填写具体程序文件，如 /app/nginx/sbin/nginx 或 /app/crest/crest", bin)
	}
	if strings.ContainsAny(bin, `/\`) {
		if info, err := os.Stat(bin); err == nil && info.IsDir() {
			return fmt.Errorf("可执行文件路径 %q 是目录；请填写具体程序文件，如 /app/nginx/sbin/nginx 或 /app/crest/crest", bin)
		}
	}
	return nil
}

func validateNginxBinary(bin string) error {
	if err := nginxBinaryDirectoryError(bin); err != nil {
		return err
	}
	if !strings.ContainsAny(bin, `/\`) {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("找不到反向代理可执行文件 %q: %w", bin, err)
		}
		return nil
	}
	info, err := os.Stat(bin)
	if err != nil {
		return fmt.Errorf("无法读取反向代理可执行文件 %q: %w", bin, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("反向代理可执行文件 %q 不是普通文件", bin)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return fmt.Errorf("反向代理可执行文件 %q 没有执行权限", bin)
	}
	return nil
}

func (c *Connector) NginxGet() (map[string]any, error) {
	cur := c.nginxCfg()
	ng := cur.Resolved()
	configured := cur != nil
	binOK := validateNginxBinary(ng.Bin) == nil
	confOK := false
	if ng.ConfDir != "" {
		if fi, err := os.Stat(ng.ConfDir); err == nil && fi.IsDir() {
			confOK = true
		}
	}
	fileOK := true
	if ng.Type == "crest" || ng.ConfFile != "" {
		fileOK = false
		if ng.ConfFile != "" {
			if _, err := os.Stat(ng.ConfFile); err == nil {
				fileOK = true
			}
		}
	}
	raw := NginxConfig{}
	if cur != nil {
		raw = *cur
	}
	consoleConfigured := ng.ConsoleURL != ""
	// The URL contains a bearer token. Do not expose it through the general proxy read API.
	ng.ConsoleURL = ""
	raw.ConsoleURL = ""
	running, pid, listen := c.nginxProc(ng, binOK)
	out := map[string]any{
		"configured":         configured,
		"console_configured": consoleConfigured,
		"config":             ng,  // 补全默认值后的生效配置（运行态展示用）
		"raw":                raw, // 原始存储值（设置表单回填用，空字段保持为空）
		"bin_ok":             binOK,
		"conf_ok":            confOK,
		"file_ok":            fileOK,
		"running":            running,
		"pid":                pid,
		"listen":             listen,
	}
	c.addNginxWatch(out)
	return out, nil
}

var (
	pidRe    = regexp.MustCompile(`pid=(\d+)`)
	listenRe = regexp.MustCompile(`listening=(\S+)`)
)

// nginxProc 探测反代进程运行状态/PID/监听端口：
// Crest 通过 -s status 判活并读取业务监听地址；独立 Web 控制页面从 console_url 取得。
func (c *Connector) nginxProc(ng NginxConfig, binOK bool) (bool, int, string) {
	if !binOK {
		return false, 0, ""
	}
	if ng.Type == "crest" {
		if ng.ConfFile == "" {
			return false, 0, ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, ng.Bin, "-s", "status", "-c", ng.ConfFile)
		if d := filepath.Dir(ng.Bin); d != "." {
			cmd.Dir = d
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return false, 0, "" // 控制通道不可达 = 未运行
		}
		pid, listen := 0, ""
		if m := pidRe.FindSubmatch(out); m != nil {
			pid, _ = strconv.Atoi(string(m[1]))
		}
		if m := listenRe.FindSubmatch(out); m != nil {
			listen = string(m[1])
		}
		return true, pid, listen
	}
	// nginx：读 <prefix>/logs/nginx.pid
	base := ng.Prefix
	if base == "" {
		base = filepath.Dir(ng.Bin)
	}
	if base == "." || base == "" {
		return false, 0, ""
	}
	paths := []string{filepath.Join(base, "logs", "nginx.pid")}
	if runtime.GOOS == "linux" {
		paths = append(paths, "/run/nginx.pid", "/var/run/nginx.pid")
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		if pid > 0 && processAlive(pid) && nginxPIDMatchesBinary(pid, ng.Bin) {
			return true, pid, ""
		}
	}
	return false, 0, ""
}

func nginxPIDMatchesBinary(pid int, bin string) bool {
	if runtime.GOOS != "linux" {
		return true
	}
	if !filepath.IsAbs(bin) {
		resolved, err := exec.LookPath(bin)
		if err != nil {
			return false
		}
		bin = resolved
	}
	actual, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	if err != nil {
		return false
	}
	wantInfo, wantErr := os.Stat(bin)
	actualInfo, actualErr := os.Stat(actual)
	return wantErr == nil && actualErr == nil && os.SameFile(wantInfo, actualInfo)
}

// nginxLogDir 反代日志目录：crest = <程序目录>/log；nginx = <prefix>/logs
func (c *Connector) nginxLogDir() (string, error) {
	ng := c.nginxCfg().Resolved()
	binDir := filepath.Dir(ng.Bin)
	if ng.Type == "crest" {
		if binDir == "." {
			return "", fmt.Errorf("可执行文件路径未含目录，无法定位 crest 日志目录（log/）")
		}
		return filepath.Join(binDir, "log"), nil
	}
	base := ng.Prefix
	if base == "" {
		base = binDir
	}
	if base == "." || base == "" {
		return "", fmt.Errorf("无法定位 nginx 日志目录（logs/），请在设置里填前缀目录")
	}
	return filepath.Join(base, "logs"), nil
}

// NginxLogList 列出反代日志目录下的日志文件
func (c *Connector) NginxLogList() (map[string]any, error) {
	dir, err := c.nginxLogDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{"files": []proto.FileInfo{}, "dir": dir}, nil
		}
		return nil, err
	}
	files := []proto.FileInfo{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fi, ferr := e.Info()
		if ferr != nil {
			continue
		}
		files = append(files, proto.FileInfo{
			Name: e.Name(), Size: fi.Size(),
			ModTime: fi.ModTime().Format("2006-01-02 15:04:05"),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return map[string]any{"files": files, "dir": dir}, nil
}

// NginxLogTail 读取反代日志文件尾部（仅限日志目录内单层文件）
func (c *Connector) NginxLogTail(p proto.LogsPayload) (map[string]any, error) {
	if !validFileName(p.File) {
		return nil, fmt.Errorf("非法日志文件名 %q", p.File)
	}
	dir, err := c.nginxLogDir()
	if err != nil {
		return nil, err
	}
	if p.Lines > 10000 {
		p.Lines = 10000
	}
	target, err := containedPath(dir, p.File)
	if err != nil {
		return nil, err
	}
	lines, err := logfile.ReadLastLines(target, p.Lines)
	if err != nil {
		return nil, err
	}
	logfile.Decode(lines, p.Encoding)
	return map[string]any{"lines": lines}, nil
}

// NginxDeleteFile 删除配置目录内的文件（禁止穿越/绝对路径）
func (c *Connector) NginxDeleteFile(p proto.FilePathPayload) (map[string]any, error) {
	target, err := c.nginxFilePath(p.Path)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, fmt.Errorf("文件不存在: %s", p.Path)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("只能删除普通配置文件，不支持目录、符号链接或特殊文件")
	}
	if err := os.Remove(target); err != nil {
		return nil, fmt.Errorf("删除失败: %w", err)
	}
	return map[string]any{"result": "ok"}, nil
}

// NginxRenameFile renames a regular file within its current proxy directory.
func (c *Connector) NginxRenameFile(p proto.RenameFilePayload) (map[string]any, error) {
	if p.Scope != "" || !validFileName(p.NewName) {
		return nil, fmt.Errorf("非法文件名或操作范围")
	}
	source, err := c.nginxFilePath(p.Path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return nil, fmt.Errorf("文件不存在: %s", p.Path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("只能重命名普通配置文件，不能重命名目录或符号链接")
	}
	destinationRel := path.Join(path.Dir(p.Path), p.NewName)
	if destinationRel == p.Path {
		return map[string]any{"result": "ok", "path": p.Path}, nil
	}
	destination, err := c.nginxFilePath(destinationRel)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(destination); err == nil {
		return nil, fmt.Errorf("目标文件已存在: %s", destinationRel)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.Rename(source, destination); err != nil {
		return nil, fmt.Errorf("重命名文件失败: %w", err)
	}
	return map[string]any{"result": "ok", "path": destinationRel}, nil
}

// NginxRenameDir renames one directory beneath the configured proxy root.
// The target name is a single path component, never an arbitrary path.
func (c *Connector) NginxRenameDir(p proto.RenameFilePayload) (map[string]any, error) {
	if p.Scope != "" {
		return nil, fmt.Errorf("反向代理目录操作不接受前端文件范围")
	}
	if !validFileName(p.NewName) {
		return nil, fmt.Errorf("非法目录名 %q", p.NewName)
	}
	source, err := c.nginxFilePath(p.Path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return nil, fmt.Errorf("目录不存在: %s", p.Path)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("只能重命名普通目录")
	}
	destinationRel := path.Join(path.Dir(p.Path), p.NewName)
	if destinationRel == p.Path {
		return map[string]any{"result": "ok", "path": p.Path}, nil
	}
	destination, err := c.nginxFilePath(destinationRel)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(destination); err == nil {
		return nil, fmt.Errorf("目标目录已存在: %s", destinationRel)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.Rename(source, destination); err != nil {
		return nil, fmt.Errorf("重命名目录失败: %w", err)
	}
	return map[string]any{"result": "ok", "path": destinationRel}, nil
}

// NginxDeleteDir removes a selected directory and its contents, without
// allowing the configured root or a symlink target to be selected.
func (c *Connector) NginxDeleteDir(p proto.FilePathPayload) (map[string]any, error) {
	if p.Scope != "" || p.Tree || p.Offset != 0 {
		return nil, fmt.Errorf("反向代理目录操作参数无效")
	}
	target, err := c.nginxFilePath(p.Path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return nil, fmt.Errorf("目录不存在: %s", p.Path)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("只能删除普通目录，不能删除文件或符号链接")
	}
	if err := os.RemoveAll(target); err != nil {
		return nil, fmt.Errorf("删除目录失败: %w", err)
	}
	return map[string]any{"result": "ok"}, nil
}

func (c *Connector) NginxSet(p NginxConfig) (map[string]any, error) {
	c.nginxOpMu.Lock()
	defer c.nginxOpMu.Unlock()
	return c.nginxSetLocked(p)
}

// nginxSetLocked is NginxSet with nginxOpMu held.
func (c *Connector) nginxSetLocked(p NginxConfig) (map[string]any, error) {
	t := strings.TrimSpace(p.Type)
	if t != "" && t != "nginx" && t != "crest" {
		return nil, fmt.Errorf("未知反向代理类型 %q", t)
	}
	if bin := strings.TrimSpace(p.Bin); bin != "" {
		if err := nginxBinaryDirectoryError(bin); err != nil {
			return nil, err
		}
	}
	consoleURL := strings.TrimSpace(p.ConsoleURL)
	if t == "crest" && consoleURL != "" {
		if _, _, err := crestConsoleTarget(consoleURL); err != nil {
			return nil, err
		}
	}
	if t == "crest" && consoleURL == "" && !p.ClearConsoleURL {
		old := c.nginxCfg()
		if old != nil && old.Type == "crest" {
			consoleURL = old.ConsoleURL
		}
	}
	before := c.nginxCfg().Resolved()
	c.cfgMu.Lock()
	candidate := *c.cfg
	candidate.Nginx = &NginxConfig{
		Type:        t,
		Bin:         strings.TrimSpace(p.Bin),
		Prefix:      strings.TrimSpace(p.Prefix),
		ConfDir:     strings.TrimSpace(p.ConfDir),
		ConfFile:    strings.TrimSpace(p.ConfFile),
		ConsoleURL:  consoleURL,
		AutoRestart: p.AutoRestart,
	}
	err := SaveAgentConfig(c.paths.AgentConfig(), &candidate)
	if err == nil {
		c.cfg.Nginx = candidate.Nginx
	}
	c.cfgMu.Unlock()
	if err != nil {
		return nil, err
	}
	ng := c.nginxCfg().Resolved()
	created, dirErr := ensureNginxRuntimeDirs(ng)
	c.nginxWatchSettingsSaved(before, ng)
	out, err := c.NginxGet()
	if err == nil {
		addNginxDirsResult(out, created, dirErr)
	}
	return out, err
}

// addNginxDirsResult reports the runtime directories created, or why one
// could not be, without failing what was asked.
func addNginxDirsResult(out map[string]any, created []string, err error) {
	if len(created) > 0 {
		out["created_dirs"] = created
	}
	if err != nil {
		out["dirs_error"] = "创建 nginx 运行目录失败: " + err.Error()
	}
}

func (c *Connector) NginxFiles() (map[string]any, error) {
	ng, err := c.nginxResolved()
	if err != nil {
		return nil, err
	}
	root := ng.ConfDir
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("配置目录不存在: %s", root)
	}
	files := []proto.FileInfo{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil || rel == "." {
			return nil
		}
		depth := len(strings.Split(rel, string(os.PathSeparator)))
		if d.IsDir() {
			if depth >= nginxMaxDepth {
				return fs.SkipDir
			}
			return nil
		}
		if len(files) >= nginxMaxFiles {
			return fs.SkipDir
		}
		if strings.HasSuffix(d.Name(), ".jptmp") {
			return nil
		}
		fi, ferr := d.Info()
		if ferr != nil {
			return nil
		}
		files = append(files, proto.FileInfo{
			Name:     filepath.ToSlash(rel),
			Size:     fi.Size(),
			ModTime:  fi.ModTime().Format("2006-01-02 15:04:05"),
			Editable: fi.Size() <= maxEditSize,
		})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return map[string]any{"files": files, "conf_dir": root}, nil
}

func (c *Connector) NginxFileTree(p proto.FilePathPayload) (map[string]any, error) {
	if p.Scope != "" {
		return nil, fmt.Errorf("反向代理配置目录树不接受前端文件范围")
	}
	ng, err := c.nginxResolved()
	if err != nil {
		return nil, err
	}
	out, err := listDirectoryTree(ng.ConfDir, p, false)
	if err != nil {
		if p.Path == "" && errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("配置目录不存在: %s", ng.ConfDir)
		}
		return nil, err
	}
	// Preserve the resolved display path used by NginxGet/NginxFiles. Filesystem
	// containment uses the canonical root inside listDirectoryTree instead.
	out["conf_dir"], out["dir"] = ng.ConfDir, ng.ConfDir
	return out, nil
}

func (c *Connector) nginxFilePath(rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) || strings.Contains(rel, "..") {
		return "", fmt.Errorf("非法路径 %q（仅限配置目录内）", rel)
	}
	ng, err := c.nginxResolved()
	if err != nil {
		return "", err
	}
	return containedPath(ng.ConfDir, rel)
}

func (c *Connector) NginxRead(p proto.FilePathPayload) (map[string]any, error) {
	target, err := c.nginxFilePath(p.Path)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, fmt.Errorf("文件不存在: %s", p.Path)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("只能读取普通配置文件，不支持目录、符号链接或特殊文件")
	}
	if fi.Size() > maxEditSize {
		return nil, fmt.Errorf("文件超过 1MB，不支持在线编辑")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": p.Path, "content": string(data)}, nil
}

// NginxPutFile 从 server 拉取上传的文件写入配置目录或程序目录（相对路径，禁止越界）
// Extract=true 时上传的是 zip：解压到目标目录
func (c *Connector) NginxPutFile(p proto.PutFilePayload, downloaders ...fileDownloader) (map[string]any, error) {
	if p.Dest == "install" {
		return c.nginxInstall(p, downloaders...)
	}
	var base string
	if p.Dest == "bin" {
		ng := c.nginxCfg().Resolved()
		binDir := filepath.Dir(ng.Bin)
		if binDir == "." {
			return nil, fmt.Errorf("可执行文件路径未包含目录（如 D:\\crest\\crest.exe），无法确定程序目录")
		}
		base = binDir
	} else {
		ng, err := c.nginxResolved()
		if err != nil {
			return nil, err
		}
		base = ng.ConfDir
	}
	// Replacing the program waits for a start or stop under way, and keeps the
	// watch from starting half of it. The download before it does not.
	locked := false
	lock := func() {
		if p.Dest == "bin" {
			c.nginxOpMu.Lock()
			locked = true
		}
	}
	defer func() {
		if locked {
			c.nginxOpMu.Unlock()
		}
	}()
	// A program put in place may now be one that can tell where it writes.
	withDirs := func(out map[string]any, err error) (map[string]any, error) {
		if err == nil && p.Dest == "bin" {
			created, dirErr := ensureNginxRuntimeDirs(c.nginxCfg().Resolved())
			addNginxDirsResult(out, created, dirErr)
		}
		return out, err
	}
	if p.Extract && p.Path == "" {
		return withDirs(c.downloadThenExtract(p, base, p.Dest == "bin", lock, downloaders...))
	}
	target, err := containedPath(base, p.Path)
	if err != nil {
		return nil, err
	}
	if p.Extract {
		return withDirs(c.downloadThenExtract(p, target, p.Dest == "bin", lock, downloaders...))
	}
	tmp, err := containedPath(base, p.Path+".jptmp")
	if err != nil {
		return nil, err
	}
	backup, err := containedPath(base, p.Path+".bak")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, fmt.Errorf("创建目录失败: %w", err)
	}
	if err := c.downloadPayload(p.FileID, tmp, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	lock()
	backedUp := false
	if _, err := os.Stat(target); err == nil {
		if err := copyFile(target, backup); err != nil {
			_ = os.Remove(tmp)
			return nil, fmt.Errorf("备份旧文件失败: %w", err)
		}
		backedUp = true
	}
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("移除旧文件失败: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		return nil, fmt.Errorf("写入 %s 失败（若程序正在运行请先停止）: %w", p.Path, err)
	}
	// 程序目录下的可执行文件补上执行权限（windows 无影响）
	if p.Dest == "bin" {
		ext := strings.ToLower(filepath.Ext(target))
		if ext == "" || ext == ".exe" {
			_ = os.Chmod(target, 0o755)
		}
	}
	out := map[string]any{"result": "ok", "path": target, "backed_up": backedUp}
	if p.Dest == "bin" && sameFilePath(target, c.nginxCfg().Resolved().Bin) {
		return withDirs(out, nil)
	}
	return out, nil
}

func sameFilePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (c *Connector) NginxWrite(p proto.WriteFilePayload) (map[string]any, error) {
	target, err := c.nginxFilePath(p.Path)
	if err != nil {
		return nil, err
	}
	backedUp := false
	if _, err := os.Stat(target); err == nil {
		backup, err := c.nginxFilePath(p.Path + ".bak")
		if err != nil {
			return nil, err
		}
		if err := copyFile(target, backup); err != nil {
			return nil, fmt.Errorf("备份旧文件失败: %w", err)
		}
		backedUp = true
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(target, []byte(p.Content), 0o644); err != nil {
		return nil, fmt.Errorf("写入失败: %w", err)
	}
	return map[string]any{"result": "ok", "backed_up": backedUp}, nil
}

// NginxExec 只执行配置好的反向代理程序的固定动作，不开放任意命令
func (c *Connector) NginxExec(p proto.NginxExecPayload) (map[string]any, error) {
	if p.Op == "start" || p.Op == "stop" || p.Op == "reload" {
		c.nginxOpMu.Lock()
		defer c.nginxOpMu.Unlock()
	}
	ng, err := c.nginxResolved()
	if err != nil {
		return nil, err
	}
	if p.Op == "stop" && ng.AutoRestart {
		// Before the stop, which returns while the proxy is still ending, and
		// whatever becomes of it: once asked to stop, it is not started again.
		c.setNginxWatch(false, true)
	}
	if err := validateNginxBinary(ng.Bin); err != nil {
		return nil, err
	}
	// Missing log and temp directories stop nginx before it reads its config.
	var created []string
	var dirErr error
	if p.Op == "start" || p.Op == "test" || p.Op == "reload" {
		created, dirErr = ensureNginxRuntimeDirs(ng)
	}
	note := nginxCreatedNote(created)
	if dirErr != nil {
		note = "创建 nginx 运行目录失败: " + dirErr.Error()
	}
	// start：后台拉起反代进程（不占用 agent 生命周期）
	if p.Op == "start" {
		out, err := c.nginxStart(ng)
		if err == nil && out["ok"] == true && ng.AutoRestart {
			c.nginxComesUp(ng)
			c.setNginxWatch(true, false)
		}
		if err == nil && note != "" {
			out["output"] = note + "\n" + out["output"].(string)
		}
		return out, err
	}
	var args []string
	var workDir string
	if ng.Type == "crest" {
		if ng.ConfFile == "" {
			return nil, fmt.Errorf("crest 未配置配置文件路径")
		}
		switch p.Op {
		case "test":
			args = []string{"-t", "-c", ng.ConfFile}
		case "reload":
			args = []string{"-s", "reload", "-c", ng.ConfFile}
		case "stop":
			args = []string{"-s", "stop", "-c", ng.ConfFile}
		case "status":
			args = []string{"-s", "status", "-c", ng.ConfFile}
		case "version":
			args = []string{"-v"}
		default:
			return nil, fmt.Errorf("未知操作 %q", p.Op)
		}
		if d := filepath.Dir(ng.Bin); d != "." {
			workDir = d
		}
	} else {
		switch p.Op {
		case "test":
			args = []string{"-t"}
		case "reload":
			args = []string{"-s", "reload"}
		case "stop":
			args = []string{"-s", "stop"}
		case "version":
			args = []string{"-v"}
		default:
			return nil, fmt.Errorf("未知操作 %q", p.Op)
		}
		if ng.Prefix != "" {
			args = append(args, "-p", ng.Prefix)
			workDir = ng.Prefix
		}
		if ng.ConfFile != "" {
			args = append(args, "-c", ng.ConfFile)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), nginxExecTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ng.Bin, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	out, runErr := cmd.CombinedOutput()
	text := string(out)
	if !utf8.ValidString(text) {
		if b, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), out); err == nil {
			text = string(b)
		}
	}
	if note != "" {
		text = note + "\n" + text
	}
	res := map[string]any{
		"ok":      runErr == nil,
		"command": ng.Bin + " " + strings.Join(args, " "),
		"output":  strings.TrimSpace(text),
	}
	if runErr != nil {
		res["error"] = runErr.Error()
	}
	return res, nil
}

// nginxStartArgs returns the arguments the proxy is started with, and the
// directory it is started in ("" for the Agent's).
func nginxStartArgs(ng NginxConfig) (args []string, workDir string, err error) {
	if ng.Type == "crest" {
		if ng.ConfFile == "" {
			return nil, "", fmt.Errorf("crest 未配置配置文件路径")
		}
		if d := filepath.Dir(ng.Bin); d != "." {
			workDir = d
		}
		return []string{"-c", ng.ConfFile}, workDir, nil
	}
	if ng.Prefix != "" {
		args = append(args, "-p", ng.Prefix)
		workDir = ng.Prefix
	}
	if ng.ConfFile != "" {
		args = append(args, "-c", ng.ConfFile)
	}
	return args, workDir, nil
}

// nginxStart 后台拉起反代进程：crest 用 -c 前台进程需分离；nginx 无参启动自身会 daemon 化。
// 输出直接写入日志文件（crest 为 stdio.log，nginx 为 console.log），Agent 退出后进程不受影响。调用方持有 nginxOpMu。
func (c *Connector) nginxStart(ng NginxConfig) (map[string]any, error) {
	args, workDir, err := nginxStartArgs(ng)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(ng.Bin, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	command := ng.Bin + " " + strings.Join(args, " ")
	console, err := c.openNginxConsole(ng)
	if err != nil {
		return nil, fmt.Errorf("启动失败: %w", err)
	}
	consolePath := console.Name()
	fmt.Fprintf(console, "\n--- jarpilot: starting %s at %s ---\n", command, time.Now().Format(time.RFC3339))
	// From here on the file holds only what the program itself writes.
	info, err := console.Stat()
	if err != nil {
		_ = console.Close()
		return nil, fmt.Errorf("启动失败: %w", err)
	}
	// 必须是 *os.File：其他 io.Writer 会经由 Agent 持有的管道，Agent 退出后写入方收到 SIGPIPE
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, console, console
	// 独立会话，脱离 agent 生命周期
	applyDetachedSysProcAttr(cmd)
	err = cmd.Start()
	_ = console.Close()
	if err != nil {
		return nil, fmt.Errorf("启动失败: %w", err)
	}
	started := "已在后台启动（未开启异常退出自动拉起；可在反向代理设置中开启）"
	if ng.AutoRestart {
		started = "已在后台启动（已开启异常退出自动拉起）"
	}
	// A program that stops at once failed to start, and says why; one still
	// running after a moment (nginx on Windows, Crest) has started. nginx on
	// Linux and macOS hands over to its master and its launcher exits.
	done, gone := make(chan error, 1), make(chan struct{})
	go func() { done <- cmd.Wait(); close(gone) }()
	select {
	case err := <-done:
		text := nginxConsoleOutput(consolePath, info.Size())
		if err != nil {
			return map[string]any{"ok": false, "command": command, "output": text, "error": err.Error()}, nil
		}
		if text != "" {
			started = text + "\n" + started
		}
	case <-time.After(nginxStartSettle):
		c.nginxWatchMu.Lock()
		c.nginxWatch.child = &nginxChild{command: command, pid: cmd.Process.Pid, gone: gone}
		c.nginxWatchMu.Unlock()
	}
	return map[string]any{"ok": true, "command": command, "output": started}, nil
}
