package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const backupsKeep = 5

var downloadFileIDRe = regexp.MustCompile(`^[a-f0-9]{16}\.(jar|bin)$`)

// ServerHTTPBase 由 ws://host:port 推导 http://host:port（agent 拉取文件用）
func ServerHTTPBase(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	u := strings.TrimSuffix(NormalizeServerURL(raw), "/ws/agent")
	if strings.HasPrefix(u, "ws://") {
		return "http://" + strings.TrimPrefix(u, "ws://")
	}
	if strings.HasPrefix(u, "wss://") {
		return "https://" + strings.TrimPrefix(u, "wss://")
	}
	return u
}

func supIsActive(st Status) bool {
	return st.State == StateRunning || st.State == StateStarting || st.State == StateBackoff
}

// UpdateJar 从 server 拉取新 jar：校验 -> 停止 -> 备份旧版 -> 替换 -> 拉起
func (c *Connector) UpdateJar(name string, p proto.UpdateJarPayload, downloaders ...fileDownloader) (map[string]any, error) {
	if _, err := cleanBackupNote(p.Note); err != nil {
		return nil, err
	}
	c.mgr.jarFilesMu.Lock()
	defer c.mgr.jarFilesMu.Unlock()
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	spec := sup.Spec()
	if spec.Kind == "nacos" || spec.Kind == "redis" || spec.Kind == "minio" || spec.Kind == "rustfs" {
		return nil, fmt.Errorf("%s 不是普通 JAR 服务，不能使用 JAR 更新", spec.Kind)
	}
	if spec.JarPath == "" {
		return nil, fmt.Errorf("服务 %s 未配置 jar 路径，无法更新", name)
	}

	// 首次部署时目标目录可能不存在
	if err := os.MkdirAll(filepath.Dir(spec.JarPath), 0o755); err != nil {
		return nil, fmt.Errorf("创建 jar 所在目录失败: %w", err)
	}
	tmp := spec.JarPath + ".jptmp"
	var downloadErr error
	if p.TransferID == "" {
		downloadErr = c.downloadFileWithTimeout(p.FileID, tmp, p.SHA256, proto.AgentUpgradeTimeout(p.Size), p.DownloadBaseURL)
	} else {
		downloadErr = c.downloadPayload(p.FileID, tmp, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...)
	}
	if err := downloadErr; err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	preflight, err := CheckJarCompatibility(spec, c.cfg, tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("JAR/JDK 预检失败: %w", err)
	}
	if err := preflight.CompatibilityError(); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	if supIsActive(sup.Status()) || p.Restart {
		if err := c.mgr.EnsureDependencies(name); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
	}
	if err := sup.beginDeployment(); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	defer sup.endDeployment()

	wasRunning := supIsActive(sup.Status())
	if wasRunning {
		if err := sup.deploymentStop(); err != nil {
			_ = os.Remove(tmp)
			return nil, fmt.Errorf("停止服务失败: %w", err)
		}
	}

	backup, err := c.backupJar(name, spec.JarPath, p.Note)
	if err != nil {
		_ = os.Remove(tmp)
		if wasRunning {
			_ = sup.deploymentStart()
		}
		return nil, fmt.Errorf("备份旧 jar 失败: %w", err)
	}

	// Windows 上 rename 不能覆盖已存在文件
	if err := os.Remove(spec.JarPath); err != nil && !os.IsNotExist(err) {
		_ = os.Remove(tmp)
		if wasRunning {
			_ = sup.deploymentStart()
		}
		return nil, fmt.Errorf("移除旧 jar 失败（可能仍被占用）: %w", err)
	}
	if err := os.Rename(tmp, spec.JarPath); err != nil {
		_ = os.Remove(tmp)
		return nil, c.failJarDeployment(sup, spec, backup, wasRunning, fmt.Errorf("替换 jar 失败: %w", err))
	}

	restarted := false
	if wasRunning || p.Restart {
		previousRestarts := sup.Status().Restarts
		if err := sup.deploymentStart(); err != nil {
			return nil, c.failJarDeployment(sup, spec, backup, wasRunning, fmt.Errorf("新 JAR 启动失败: %w", err))
		}
		if err := waitForDeployment(sup, spec, previousRestarts); err != nil {
			return nil, c.failJarDeployment(sup, spec, backup, wasRunning, fmt.Errorf("新 JAR 验收失败: %w", err))
		}
		restarted = true
	}
	return map[string]any{"result": "ok", "backup": backup, "restarted": restarted, "verified": restarted, "java_preflight": preflight}, nil
}

func (c *Connector) failJarDeployment(sup *Supervisor, spec *ServiceSpec, backup string, wasRunning bool, cause error) error {
	if err := sup.deploymentStop(); err != nil {
		return fmt.Errorf("%w；停止失败的新进程后才能回滚: %v", cause, err)
	}
	if backup == "" {
		return fmt.Errorf("%w；首次部署没有旧 JAR 备份，无法自动回滚", cause)
	}
	src := filepath.Join(c.serviceBackupDir(spec.Name), backup)
	if err := copyFile(src, spec.JarPath); err != nil {
		return fmt.Errorf("%w；恢复旧 JAR 失败: %v", cause, err)
	}
	if wasRunning {
		previousRestarts := sup.Status().Restarts
		if err := sup.deploymentStart(); err != nil {
			return fmt.Errorf("%w；已恢复旧 JAR，但旧服务启动失败: %v", cause, err)
		}
		if err := waitForDeployment(sup, spec, previousRestarts); err != nil {
			return fmt.Errorf("%w；已恢复旧 JAR，但旧服务验收失败: %v", cause, err)
		}
	}
	return fmt.Errorf("%w；已自动回滚到备份 %s", cause, backup)
}

// downloadAndExtract 下载 zip 并解压到 targetDir（覆盖同名文件，不做逐个 .bak）
func (c *Connector) downloadAndExtract(p proto.PutFilePayload, targetDir string, chmodBin bool, downloaders ...fileDownloader) (map[string]any, error) {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建目录失败: %w", err)
	}
	arc, err := containedPath(targetDir, ".jpup.zip")
	if err != nil {
		return nil, err
	}
	defer os.Remove(arc)
	if err := c.downloadPayload(p.FileID, arc, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}
	n, err := extractZip(arc, targetDir, false)
	if err != nil {
		return nil, fmt.Errorf("解压失败: %w", err)
	}
	if chmodBin {
		chmodExecutables(targetDir)
	}
	return map[string]any{"result": "ok", "extracted": n, "path": targetDir}, nil
}

// chmodExecutables 给无扩展名/.exe 文件补执行权限（windows 无影响）
func chmodExecutables(dir string) {
	_ = filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext == "" || ext == ".exe" {
			_ = os.Chmod(path, 0o755)
		}
		return nil
	})
}

func (c *Connector) downloadFile(fileID, dst, wantSHA string, baseURLs ...string) error {
	return c.downloadFileWithTimeout(fileID, dst, wantSHA, 10*time.Minute, baseURLs...)
}

func (c *Connector) downloadFileWithTimeout(fileID, dst, wantSHA string, timeout time.Duration, baseURLs ...string) error {
	base := ServerHTTPBase(c.cfg.ServerURL)
	if len(baseURLs) > 0 && baseURLs[0] != "" {
		base = baseURLs[0]
	}
	if base == "" {
		return fmt.Errorf("缺少文件下载地址：请更新控制端和 Agent，或在 Agent 配置 server_url")
	}
	base, err := proto.NormalizeDownloadBase(base)
	if err != nil {
		return err
	}
	if !downloadFileIDRe.MatchString(fileID) {
		return fmt.Errorf("非法下载文件 ID")
	}
	url := base + "/api/files/" + fileID
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-JarPilot-Token", c.cfg.Token)
	client := &http.Client{
		Timeout: timeout,
		// Never forward the control token to a redirect destination.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if strings.HasPrefix(url, "https://") {
		tlsCfg, err := c.tlsConfig()
		if err != nil {
			return err
		}
		client.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("从控制端下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("从控制端下载失败: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	closeErr := f.Close()
	if err != nil {
		return fmt.Errorf("下载中断: %w", err)
	}
	if closeErr != nil {
		return closeErr
	}
	if got := hex.EncodeToString(h.Sum(nil)); wantSHA != "" && got != wantSHA {
		return fmt.Errorf("文件校验失败: sha256 %s != %s", got, wantSHA)
	}
	return nil
}

// PutFile 推送文件到目标路径（配置文件等）；已存在的旧文件先复制为 .bak
// Extract=true 时上传的是 zip：解压到 scope 目录（Path 为子目录，可为空）
func (c *Connector) PutFile(name string, p proto.PutFilePayload, downloaders ...fileDownloader) (map[string]any, error) {
	web := isWebScope(p.Scope)
	if p.Note != "" && !web {
		return nil, fmt.Errorf("备份备注仅支持前端目录更新")
	}
	if _, err := cleanBackupNote(p.Note); err != nil {
		return nil, err
	}
	if p.WebBackupID != "" && !web {
		return nil, fmt.Errorf("前端备份凭据只能用于前端目录上传")
	}
	if web {
		c.mgr.webFilesMu.Lock()
		defer c.mgr.webFilesMu.Unlock()
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	var backup map[string]any
	if web {
		// Resolve once, then pin the actual write to that canonical directory even
		// if another request edits the service's WebDirs while data is in flight.
		var root string
		backup, root, err = c.ensureWebBackupLocked(name, p.Scope, p.WebBackupID, sup, p.Note)
		if err != nil {
			return nil, err
		}
		sup = &Supervisor{spec: &ServiceSpec{WebDirs: []string{root}}}
		p.Scope = "web"
	}
	out, err := c.putFileIntoScope(sup, p, downloaders...)
	if err == nil && web {
		out["web_backup"] = backup
	}
	return out, err
}

func (c *Connector) putFileIntoScope(sup *Supervisor, p proto.PutFilePayload, downloaders ...fileDownloader) (map[string]any, error) {
	if p.Extract {
		base, err := c.serviceScopeDir(sup, p.Scope)
		if err != nil {
			return nil, err
		}
		targetDir := base
		if p.Path != "" {
			targetDir, err = containedPath(base, p.Path)
			if err != nil {
				return nil, err
			}
		}
		return c.downloadAndExtract(p, targetDir, false, downloaders...)
	}
	target, err := c.resolveFilePath(sup, p.Path, p.Scope)
	if err != nil {
		return nil, err
	}
	tmp, err := c.resolveFilePath(sup, p.Path+".jptmp", p.Scope)
	if err != nil {
		return nil, err
	}
	backup, err := c.resolveFilePath(sup, p.Path+".bak", p.Scope)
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
		return nil, fmt.Errorf("写入 %s 失败: %w", target, err)
	}
	return map[string]any{"result": "ok", "path": target, "backed_up": backedUp}, nil
}

func (c *Connector) serviceBackupDir(name string) string {
	return filepath.Join(c.paths.BackupsDir(), name)
}

func (c *Connector) backupJar(name, jarPath string, notes ...string) (string, error) {
	note := ""
	if len(notes) > 0 {
		note = notes[0]
	}
	if _, err := cleanBackupNote(note); err != nil {
		return "", err
	}
	if _, err := os.Stat(jarPath); os.IsNotExist(err) {
		return "", nil
	}
	dir := c.serviceBackupDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	backupName := time.Now().Format("20060102-150405") + ".jar"
	if err := copyFile(jarPath, filepath.Join(dir, backupName)); err != nil {
		return "", err
	}
	if err := writeBackupNote(dir, backupName, note); err != nil {
		_ = os.Remove(filepath.Join(dir, backupName))
		return "", fmt.Errorf("保存备份备注失败: %w", err)
	}
	c.pruneBackups(dir)
	return backupName, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func (c *Connector) pruneBackups(dir string) {
	infos, err := listBackupFiles(dir)
	if err != nil {
		return
	}
	for i := backupsKeep; i < len(infos); i++ {
		_ = os.Remove(filepath.Join(dir, infos[i].File))
		removeBackupNote(dir, infos[i].File)
	}
}

// listBackupFiles 按时间倒序（最新在前）
func listBackupFiles(dir string) ([]proto.BackupInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []proto.BackupInfo{}, nil
		}
		return nil, err
	}
	out := []proto.BackupInfo{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jar") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		note, err := readBackupNote(dir, e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, proto.BackupInfo{
			File: e.Name(), Size: fi.Size(),
			ModTime: fi.ModTime().Format("2006-01-02 15:04:05"),
			Note:    note,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File > out[j].File })
	return out, nil
}

func (c *Connector) ListBackups(name string) ([]proto.BackupInfo, error) {
	c.mgr.jarFilesMu.Lock()
	defer c.mgr.jarFilesMu.Unlock()
	if _, err := c.mgr.Get(name); err != nil {
		return nil, err
	}
	return listBackupFiles(c.serviceBackupDir(name))
}

var backupFileRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}\.jar$`)

// Rollback 回滚到指定备份（留空取最新）：停止 -> 当前版本入备份 -> 恢复 -> 拉起
func (c *Connector) Rollback(name string, p proto.RollbackPayload) (map[string]any, error) {
	if _, err := cleanBackupNote(p.Note); err != nil {
		return nil, err
	}
	c.mgr.jarFilesMu.Lock()
	defer c.mgr.jarFilesMu.Unlock()
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	spec := sup.Spec()
	if spec.JarPath == "" {
		return nil, fmt.Errorf("服务 %s 未配置 jar 路径", name)
	}
	dir := c.serviceBackupDir(name)

	file := p.File
	if file == "" {
		infos, err := listBackupFiles(dir)
		if err != nil {
			return nil, err
		}
		if len(infos) == 0 {
			return nil, fmt.Errorf("服务 %s 没有可用备份", name)
		}
		file = infos[0].File
	}
	if !backupFileRe.MatchString(file) {
		return nil, fmt.Errorf("非法备份文件名 %q", file)
	}
	src := filepath.Join(dir, file)
	if _, err := os.Stat(src); err != nil {
		return nil, fmt.Errorf("备份 %s 不存在", file)
	}

	if err := c.mgr.EnsureDependencies(name); err != nil {
		return nil, err
	}
	wasRunning := supIsActive(sup.Status())
	if wasRunning {
		if err := sup.Stop(); err != nil {
			return nil, fmt.Errorf("停止服务失败: %w", err)
		}
	}
	if _, err := c.backupJar(name, spec.JarPath, p.Note); err != nil {
		if wasRunning {
			_ = sup.Start()
		}
		return nil, fmt.Errorf("备份当前版本失败: %w", err)
	}
	if err := copyFile(src, spec.JarPath); err != nil {
		return nil, fmt.Errorf("恢复备份失败: %w", err)
	}
	if err := sup.Start(); err != nil {
		return nil, fmt.Errorf("已恢复 %s 但启动失败: %w", file, err)
	}
	return map[string]any{"result": "ok", "restored": file}, nil
}
