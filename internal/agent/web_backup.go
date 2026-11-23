package agent

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const webBackupTTL = time.Hour

var webBackupNameRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}\.[0-9]{9}-[a-f0-9]{16}\.zip$`)

type webBackupInfo struct {
	File         string `json:"file"`
	Path         string `json:"path"`
	Size         int64  `json:"size"`
	ModTime      string `json:"mod_time"`
	Note         string `json:"note,omitempty"`
	RollbackRole string `json:"rollback_role,omitempty"`
	RollbackAt   string `json:"rollback_at,omitempty"`
}

type webBackupReceipt struct {
	service, root, directory string
	expires                  time.Time
	backup                   *webBackupInfo
	fileInfo                 os.FileInfo
	skipped                  bool
	reason                   string
}

func (r webBackupReceipt) result(id string) map[string]any {
	return map[string]any{"backup_id": id, "backup": r.backup, "skipped": r.skipped, "reason": r.reason, "path": r.directory}
}

func webPathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

func webPathContains(parent, path string) bool {
	rel, err := filepath.Rel(webPathKey(parent), webPathKey(path))
	return err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// The data directory is administrator configured. Resolve its OS-level aliases,
// then refuse links or non-directories in every backup-owned path component.
func safeWebBackupDir(base, service, root string, create bool) (string, error) {
	if !nameRe.MatchString(service) {
		return "", fmt.Errorf("非法服务名")
	}
	hash := sha256.Sum256([]byte(webPathKey(root)))
	return safeBackupDirectory(base, []string{"backups", service, "web", hex.EncodeToString(hash[:])}, create)
}

func safeBackupDirectory(base string, parts []string, create bool) (string, error) {
	data, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", fmt.Errorf("无法读取 Agent 数据目录: %w", err)
	}
	data, err = filepath.Abs(data)
	if err != nil {
		return "", err
	}
	dir := data
	missing := false
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		if missing && !create {
			continue
		}
		fi, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			if !create {
				missing = true
				continue
			}
			if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
				return "", fmt.Errorf("创建备份目录失败: %w", err)
			}
			fi, err = os.Lstat(dir)
		}
		if err != nil {
			return "", fmt.Errorf("检查备份目录失败: %w", err)
		}
		if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("备份目录不安全（符号链接或非目录）: %s", dir)
		}
	}
	return dir, nil
}

func (c *Connector) webBackupLocation(name, scope string, sup *Supervisor) (root, dir string, err error) {
	if !isWebScope(scope) {
		return "", "", fmt.Errorf("整目录备份仅支持前端目录")
	}
	configured, err := c.serviceScopeDir(sup, scope)
	if err != nil {
		return "", "", err
	}
	if fi, statErr := os.Lstat(configured); statErr == nil && (!fi.IsDir() || fi.Mode()&os.ModeSymlink != 0) {
		return "", "", fmt.Errorf("前端根路径必须是普通目录，不能是符号链接: %s", configured)
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return "", "", statErr
	}
	root, err = resolveExistingPath(configured)
	if err != nil {
		return "", "", fmt.Errorf("解析前端目录失败: %w", err)
	}
	dir, err = safeWebBackupDir(c.paths.Base, name, root, false)
	if err != nil {
		return "", "", err
	}
	backupBase, err := resolveExistingPath(c.paths.BackupsDir())
	if err != nil {
		return "", "", err
	}
	if webPathContains(root, backupBase) || webPathContains(backupBase, root) {
		return "", "", fmt.Errorf("前端目录与 Agent 备份目录不能相互包含")
	}
	// A different service may expose a common ancestor of this backup directory.
	for _, spec := range c.mgr.AllSpecs() {
		for _, path := range spec.WebDirs {
			public, resolveErr := resolveExistingPath(path)
			if resolveErr != nil {
				return "", "", fmt.Errorf("无法确认前端公开目录的备份边界: %w", resolveErr)
			}
			if webPathContains(public, dir) {
				return "", "", fmt.Errorf("前端备份目录不能位于任何已配置的前端公开目录内")
			}
		}
	}
	return root, dir, nil
}

func (c *Connector) PrepareWebBackup(name, scope string, notes ...string) (map[string]any, error) {
	c.mgr.webFilesMu.Lock()
	defer c.mgr.webFilesMu.Unlock()
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	result, _, err := c.ensureWebBackupLocked(name, scope, "", sup, notes...)
	return result, err
}

// A caller keeps webFilesMu until its write finishes. The returned root is the
// exact canonical directory that was backed up, independent of later spec edits.
func (c *Connector) ensureWebBackupLocked(name, scope, id string, sup *Supervisor, notes ...string) (map[string]any, string, error) {
	note := ""
	if len(notes) > 0 {
		note = notes[0]
	}
	var err error
	if note, err = cleanBackupNote(note); err != nil {
		return nil, "", err
	}
	root, dir, err := c.webBackupLocation(name, scope, sup)
	if err != nil {
		return nil, "", err
	}
	now := time.Now()
	for key, receipt := range c.mgr.webBackupReceipts {
		if !now.Before(receipt.expires) {
			delete(c.mgr.webBackupReceipts, key)
		}
	}
	if id != "" {
		r, ok := c.mgr.webBackupReceipts[id]
		if !ok || r.service != name || webPathKey(r.root) != webPathKey(root) || !pathsEqual(r.directory, dir) {
			return nil, "", fmt.Errorf("前端备份凭据无效、已过期或目标目录已改变，请重新开始上传")
		}
		if note != "" && (r.backup == nil || r.backup.Note != note) {
			return nil, "", fmt.Errorf("使用前端备份凭据时，备注必须与准备备份时填写的一致")
		}
		if r.backup != nil {
			fi, err := os.Lstat(r.backup.Path)
			if err != nil || !fi.Mode().IsRegular() || r.fileInfo == nil || !os.SameFile(fi, r.fileInfo) || fi.Size() != r.fileInfo.Size() || !fi.ModTime().Equal(r.fileInfo.ModTime()) {
				return nil, "", fmt.Errorf("更新前的前端备份已丢失或被修改，请重新开始上传")
			}
		}
		return r.result(id), root, nil
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, "", err
	}
	id = hex.EncodeToString(random[:])
	r := webBackupReceipt{service: name, root: root, directory: dir, expires: now.Add(webBackupTTL)}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) || (err == nil && len(entries) == 0) {
		r.skipped = true
		r.reason = "前端目录不存在或为空，本次为首次部署，无旧版本需要备份"
	} else if err != nil {
		return nil, "", fmt.Errorf("读取旧前端目录失败，已取消更新: %w", err)
	} else {
		if _, err := safeWebBackupDir(c.paths.Base, name, root, true); err != nil {
			return nil, "", err
		}
		backup, info, err := writeWebBackupZip(root, dir, now, random[:8])
		if err != nil {
			return nil, "", fmt.Errorf("备份旧前端失败，已取消更新: %w", err)
		}
		if err := writeBackupNote(dir, backup.File, note); err != nil {
			_ = os.Remove(backup.Path)
			return nil, "", fmt.Errorf("保存前端备份备注失败: %w", err)
		}
		backup.Note = note
		r.backup, r.fileInfo = &backup, info
		if err := pruneWebBackups(dir, backup.File); err != nil {
			return nil, "", fmt.Errorf("清理前端历史备份失败，已取消更新: %w", err)
		}
	}
	if c.mgr.webBackupReceipts == nil {
		c.mgr.webBackupReceipts = make(map[string]webBackupReceipt)
	}
	c.mgr.webBackupReceipts[id] = r
	return r.result(id), root, nil
}

// replaceWebDirectory applies a complete frontend build after its old root has
// been backed up. Extraction is staged outside the public root, so stale hashed
// assets and prior per-file .bak copies cannot enter the next backup.
func (c *Connector) replaceWebDirectory(root string, p proto.PutFilePayload, downloaders ...fileDownloader) (map[string]any, error) {
	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, fmt.Errorf("创建前端父目录失败: %w", err)
	}
	archive, err := os.CreateTemp(c.paths.Base, ".jarpilot-web-upload-*.zip")
	if err != nil {
		return nil, err
	}
	archivePath := archive.Name()
	if err := archive.Close(); err != nil {
		_ = os.Remove(archivePath)
		return nil, err
	}
	defer os.Remove(archivePath)
	if err := c.downloadPayload(p.FileID, archivePath, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("前端 ZIP 无效: %w", err)
	}
	defer reader.Close()
	stage, err := os.MkdirTemp(parent, ".jarpilot-web-next-*")
	if err != nil {
		return nil, err
	}
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stage)
		}
	}()
	count, err := extractWebRollbackZip(&reader.Reader, stage)
	if err != nil {
		return nil, fmt.Errorf("校验或解压新前端失败，旧目录未修改: %w", err)
	}
	if count == 0 {
		return nil, fmt.Errorf("新前端 ZIP 没有文件，拒绝清空旧目录")
	}
	c.mgr.opMu.Lock()
	defer c.mgr.opMu.Unlock()
	current, statErr := os.Lstat(root)
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, statErr
	}
	if statErr == nil && (!current.IsDir() || current.Mode()&os.ModeSymlink != 0) {
		return nil, fmt.Errorf("前端根目录已变成非普通目录，已取消更新")
	}
	mode := os.FileMode(0o755)
	if statErr == nil {
		mode = current.Mode().Perm()
	}
	if err := os.Chmod(stage, mode); err != nil {
		return nil, err
	}
	displaced := ""
	if statErr == nil {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		displaced = root + ".jarpilot-old-" + hex.EncodeToString(random[:])
		if _, err := os.Lstat(displaced); !os.IsNotExist(err) {
			return nil, fmt.Errorf("旧前端临时目录名称冲突或无法检查")
		}
		if now, err := os.Lstat(root); err != nil || !os.SameFile(current, now) {
			return nil, fmt.Errorf("前端根目录在更新期间发生变化")
		}
		if err := os.Rename(root, displaced); err != nil {
			return nil, fmt.Errorf("暂存旧前端目录失败: %w", err)
		}
	}
	if err := os.Rename(stage, root); err != nil {
		if displaced != "" {
			if restoreErr := os.Rename(displaced, root); restoreErr != nil {
				removeStage = false
				return nil, fmt.Errorf("应用新前端失败: %v；恢复旧目录也失败: %v；旧目录保留在 %s，新目录保留在 %s", err, restoreErr, displaced, stage)
			}
		}
		return nil, fmt.Errorf("应用新前端失败，旧目录已保留: %w", err)
	}
	removeStage = false
	for id, receipt := range c.mgr.webBackupReceipts {
		if webPathKey(receipt.root) == webPathKey(root) {
			delete(c.mgr.webBackupReceipts, id)
		}
	}
	result := map[string]any{"result": "ok", "path": root, "extracted": count, "replaced": true}
	if displaced != "" {
		if err := os.RemoveAll(displaced); err != nil {
			result["warning"] = "新前端已生效，但清理旧目录失败: " + err.Error()
		}
	}
	return result, nil
}

func writeWebBackupZip(root, dir string, stamp time.Time, suffix []byte) (webBackupInfo, os.FileInfo, error) {
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return webBackupInfo{}, nil, fmt.Errorf("前端根目录不存在或不安全")
	}
	file, err := os.CreateTemp(dir, ".web-backup-*.tmp")
	if err != nil {
		return webBackupInfo{}, nil, err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	archive := zip.NewWriter(file)
	err = filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := validateWebSourcePath(root, path, rootInfo); err != nil {
			return err
		}
		if path == root {
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("前端根目录在备份期间改变")
			}
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return fmt.Errorf("前端目录包含符号链接或特殊文件: %s", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !validRelativePath(filepath.ToSlash(rel)) {
			return fmt.Errorf("前端文件名无法安全备份: %s", path)
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			header.Name += "/"
		} else {
			header.Method = zip.Deflate
		}
		writer, err := archive.CreateHeader(header)
		if err != nil || info.IsDir() {
			return err
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		opened, statErr := input.Stat()
		current, currentErr := os.Lstat(path)
		if statErr != nil || currentErr != nil || !opened.Mode().IsRegular() || !current.Mode().IsRegular() || !os.SameFile(info, opened) || !os.SameFile(info, current) {
			_ = input.Close()
			return fmt.Errorf("前端文件在备份期间改变: %s", path)
		}
		n, copyErr := io.Copy(writer, input)
		after, afterErr := input.Stat()
		closeErr := input.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if afterErr != nil || n != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			return fmt.Errorf("前端文件在备份期间改变: %s", path)
		}
		return validateWebSourcePath(root, path, rootInfo)
	})
	zipErr := archive.Close()
	if err == nil {
		err = zipErr
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return webBackupInfo{}, nil, err
	}
	name := stamp.UTC().Format("20060102-150405.000000000") + "-" + hex.EncodeToString(suffix) + ".zip"
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return webBackupInfo{}, nil, fmt.Errorf("前端备份文件名已存在或无法访问")
	}
	if err := os.Rename(temporary, path); err != nil {
		return webBackupInfo{}, nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return webBackupInfo{}, nil, err
	}
	return webBackupInfo{File: name, Path: path, Size: info.Size(), ModTime: info.ModTime().Format("2006-01-02 15:04:05")}, info, nil
}

// This detects ordinary external directory replacements as well as static
// links. It is not an operating-system snapshot of concurrent external writers.
func validateWebSourcePath(root, path string, rootInfo os.FileInfo) error {
	current, err := os.Lstat(root)
	if err != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(current, rootInfo) {
		return fmt.Errorf("前端根目录在备份期间改变")
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !webPathContains(root, path) {
		return fmt.Errorf("备份文件超出前端目录")
	}
	if rel == "." {
		return nil
	}
	currentPath := root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		currentPath = filepath.Join(currentPath, part)
		info, err := os.Lstat(currentPath)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return fmt.Errorf("前端目录包含符号链接或特殊文件: %s", currentPath)
		}
	}
	return nil
}

func listWebBackupFiles(dir string) ([]webBackupInfo, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return []webBackupInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	backups := []webBackupInfo{}
	for _, entry := range entries {
		if !webBackupNameRe.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("前端备份包含非普通文件: %s", entry.Name())
		}
		note, err := readBackupNote(dir, entry.Name())
		if err != nil {
			return nil, err
		}
		backups = append(backups, webBackupInfo{File: entry.Name(), Path: filepath.Join(dir, entry.Name()), Size: info.Size(), ModTime: info.ModTime().Format("2006-01-02 15:04:05"), Note: note})
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].File > backups[j].File })
	return backups, nil
}

func pruneWebBackups(dir, latest string, preserve ...string) error {
	backups, err := listWebBackupFiles(dir)
	if err != nil {
		return err
	}
	// Keep this update's archive (and a selected rollback source) even if the
	// machine clock moved backwards or the source is the oldest retained entry.
	pinned := map[string]bool{latest: true}
	for _, file := range preserve {
		if file != "" {
			pinned[file] = true
		}
	}
	kept := 0
	for _, backup := range backups {
		if pinned[backup.File] {
			kept++
		}
	}
	for _, backup := range backups {
		if pinned[backup.File] {
			continue
		}
		if kept < backupsKeep {
			kept++
			continue
		}
		if err := os.Remove(backup.Path); err != nil {
			return err
		}
		removeBackupNote(dir, backup.File)
	}
	return nil
}

func (c *Connector) ListWebBackups(name, scope string) (map[string]any, error) {
	c.mgr.webFilesMu.Lock()
	defer c.mgr.webFilesMu.Unlock()
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	_, dir, err := c.webBackupLocation(name, scope, sup)
	if err != nil {
		return nil, err
	}
	backups, err := listWebBackupFiles(dir)
	if err != nil {
		return nil, err
	}
	state, stateErr := loadWebRollbackState(dir)
	if state != nil {
		for i := range backups {
			switch backups[i].File {
			case state.Target:
				backups[i].RollbackRole = "target"
			case state.Before:
				backups[i].RollbackRole = "before"
			}
			if backups[i].RollbackRole != "" {
				backups[i].RollbackAt = state.At.Local().Format("2006-01-02 15:04:05")
			}
		}
	}
	out := map[string]any{"path": dir, "backups": backups}
	if stateErr != nil {
		out["rollback_marker_error"] = stateErr.Error()
	}
	return out, nil
}
