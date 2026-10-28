package agent

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"jarpilot/internal/proto"
)

const maxEditSize = 1 << 20

// serviceBaseDir 服务文件的落点目录：workdir 优先，否则 jar 所在目录
func (c *Connector) serviceBaseDir(sup *Supervisor) (string, error) {
	spec := sup.Spec()
	base := spec.WorkDir
	if base == "" && spec.JarPath != "" {
		base = filepath.Dir(spec.JarPath)
	}
	if base == "" {
		return "", fmt.Errorf("服务未配置 jar 路径或工作目录")
	}
	return base, nil
}

// serviceScopeDir 解析操作根目录：scope ""=jar 目录；"web"/"web:N"=第 N 个前端目录
func (c *Connector) serviceScopeDir(sup *Supervisor, scope string) (string, error) {
	if scope == "" {
		return c.serviceBaseDir(sup)
	}
	if scope != "web" && !strings.HasPrefix(scope, "web:") {
		return "", fmt.Errorf("未知操作范围 %q", scope)
	}
	idx := 0
	if rest := strings.TrimPrefix(scope, "web:"); rest != scope {
		if rest == "" || strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return "", fmt.Errorf("非法操作范围 %q", scope)
		}
		n, err := strconv.Atoi(rest)
		if err != nil {
			return "", fmt.Errorf("非法操作范围 %q", scope)
		}
		idx = n
	}
	dirs := sup.Spec().WebDirs
	if idx < 0 || idx >= len(dirs) {
		return "", fmt.Errorf("该服务未配置第 %d 个前端目录", idx+1)
	}
	d := dirs[idx]
	if !filepath.IsAbs(d) {
		return "", fmt.Errorf("前端目录必须是绝对路径: %s", d)
	}
	return d, nil
}

func isWebScope(scope string) bool { return scope == "web" || strings.HasPrefix(scope, "web:") }

// validRelativePath uses the same conservative rules on every platform, including
// Windows drive-relative paths, alternate data streams and reserved device names.
func validRelativePath(p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.Contains(p, "..") || strings.ContainsAny(p, `\:`) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || strings.TrimRight(part, ". ") != part ||
			strings.ContainsAny(part, "<>\"|?*\x00") || strings.IndexFunc(part, func(r rune) bool { return r < 32 }) >= 0 {
			return false
		}
		device := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if device == "CON" || device == "PRN" || device == "AUX" || device == "NUL" || device == "CONIN$" || device == "CONOUT$" ||
			(len(device) == 4 && (strings.HasPrefix(device, "COM") || strings.HasPrefix(device, "LPT")) && device[3] >= '1' && device[3] <= '9') ||
			device == "COM¹" || device == "COM²" || device == "COM³" || device == "LPT¹" || device == "LPT²" || device == "LPT³" {
			return false
		}
	}
	return true
}

// resolveExistingPath resolves symlinks in the longest existing ancestor, allowing
// callers to validate destinations whose final directories do not exist yet.
func resolveExistingPath(p string) (string, error) {
	full, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		_, err := os.Lstat(full)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(full)
			if err != nil {
				return "", err
			}
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(full)
		if parent == full {
			return "", err
		}
		missing = append(missing, filepath.Base(full))
		full = parent
	}
}

func containedPath(base, rel string) (string, error) {
	if !validRelativePath(rel) {
		return "", fmt.Errorf("非法相对路径 %q", rel)
	}
	root, err := resolveExistingPath(base)
	if err != nil {
		return "", err
	}
	target := filepath.Join(base, filepath.FromSlash(rel))
	current := base
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		resolved, err := resolveExistingPath(current)
		if err != nil {
			return "", err
		}
		relative, err := filepath.Rel(root, resolved)
		if err != nil || filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return "", fmt.Errorf("路径超出操作目录: %q", rel)
		}
	}
	return target, nil
}

func (c *Connector) resolveFilePath(sup *Supervisor, p, scope string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("缺少文件路径")
	}
	if strings.Contains(p, "..") {
		return "", fmt.Errorf("非法路径 %q", p)
	}
	if filepath.IsAbs(p) {
		if scope != "" {
			return "", fmt.Errorf("前端目录内仅支持相对路径")
		}
		return p, nil
	}
	base, err := c.serviceScopeDir(sup, scope)
	if err != nil {
		return "", err
	}
	return containedPath(base, p)
}

func (c *Connector) ListFiles(name, scope string) ([]proto.FileInfo, error) {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	base, err := c.serviceScopeDir(sup, scope)
	if err != nil {
		return nil, err
	}
	if isWebScope(scope) {
		return listFilesRecursive(base, 4, 1000)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return []proto.FileInfo{}, nil
		}
		return nil, err
	}
	out := []proto.FileInfo{}
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".jptmp") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, proto.FileInfo{
			Name:     e.Name(),
			Size:     fi.Size(),
			ModTime:  fi.ModTime().Format("2006-01-02 15:04:05"),
			Editable: fi.Size() <= maxEditSize && !strings.HasSuffix(strings.ToLower(e.Name()), ".jar"),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// listFilesRecursive 递归列目录（前端 dist 有嵌套 assets）
func listFilesRecursive(root string, maxDepth, maxFiles int) ([]proto.FileInfo, error) {
	out := []proto.FileInfo{}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("目录不存在: %s", root)
	}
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
			if depth >= maxDepth {
				return fs.SkipDir
			}
			return nil
		}
		if len(out) >= maxFiles {
			return fs.SkipDir
		}
		if strings.HasSuffix(d.Name(), ".jptmp") {
			return nil
		}
		fi, ferr := d.Info()
		if ferr != nil {
			return nil
		}
		out = append(out, proto.FileInfo{
			Name:     filepath.ToSlash(rel),
			Size:     fi.Size(),
			ModTime:  fi.ModTime().Format("2006-01-02 15:04:05"),
			Editable: fi.Size() <= maxEditSize,
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// RenameWebDir 整体重命名某个前端目录（如 dist -> dist_bak），服务定义不变
func (c *Connector) RenameWebDir(name string, p proto.RenameDirPayload) (map[string]any, error) {
	c.mgr.webFilesMu.Lock()
	defer c.mgr.webFilesMu.Unlock()
	c.mgr.opMu.Lock()
	defer c.mgr.opMu.Unlock()
	if !isWebScope(p.Scope) {
		return nil, fmt.Errorf("仅支持重命名前端目录")
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	d, err := c.serviceScopeDir(sup, p.Scope)
	if err != nil {
		return nil, err
	}
	if !validFileName(p.NewName) {
		return nil, fmt.Errorf("非法目录名 %q", p.NewName)
	}
	fi, err := os.Lstat(d)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("目录不存在: %s", d)
	}
	dst := filepath.Join(filepath.Dir(d), p.NewName)
	if _, err := os.Lstat(dst); err == nil {
		return nil, fmt.Errorf("目标名称 %s 已存在", p.NewName)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	for _, other := range c.mgr.AllSpecs() {
		if other.Name == name {
			continue
		}
		for _, path := range other.WebDirs {
			if webPathContains(d, path) {
				return nil, fmt.Errorf("其它服务 %s 也使用此目录，无法安全重命名", other.Name)
			}
		}
	}
	oldRoot, err := resolveExistingPath(d)
	if err != nil {
		return nil, err
	}
	newRoot, err := resolveExistingPath(dst)
	if err != nil {
		return nil, err
	}
	oldBackupDir, err := safeWebBackupDir(c.paths.Base, name, oldRoot, false)
	if err != nil {
		return nil, err
	}
	newBackupDir, err := safeWebBackupDir(c.paths.Base, name, newRoot, false)
	if err != nil {
		return nil, err
	}
	oldBackupInfo, backupErr := os.Lstat(oldBackupDir)
	if backupErr != nil && !os.IsNotExist(backupErr) {
		return nil, backupErr
	}
	moveBackups := backupErr == nil && oldBackupDir != newBackupDir
	if moveBackups {
		if !oldBackupInfo.IsDir() || oldBackupInfo.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("原前端备份目录不是普通目录")
		}
		if _, err := os.Lstat(newBackupDir); err == nil {
			return nil, fmt.Errorf("新目录已有另一组历史备份，无法自动合并")
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	current := sup.Spec()
	next := *current
	next.WebDirs = append([]string(nil), current.WebDirs...)
	if len(current.WebDirNotes) > 0 {
		next.WebDirNotes = make(map[string]string, len(current.WebDirNotes))
		for path, note := range current.WebDirNotes {
			next.WebDirNotes[path] = note
		}
	}
	for i, path := range next.WebDirs {
		if webPathContains(d, path) {
			rel, err := filepath.Rel(d, path)
			if err != nil {
				return nil, err
			}
			renamed := filepath.Join(dst, rel)
			next.WebDirs[i] = renamed
			if note, ok := next.WebDirNotes[path]; ok {
				delete(next.WebDirNotes, path)
				next.WebDirNotes[renamed] = note
			}
		}
	}
	if err := os.Rename(d, dst); err != nil {
		return nil, fmt.Errorf("重命名失败: %w", err)
	}
	if moveBackups {
		if err := os.Rename(oldBackupDir, newBackupDir); err != nil {
			if restoreErr := os.Rename(dst, d); restoreErr != nil {
				return nil, fmt.Errorf("迁移历史备份失败: %v；恢复原目录也失败: %v", err, restoreErr)
			}
			return nil, fmt.Errorf("迁移历史备份失败，已恢复原目录: %w", err)
		}
	}
	if _, err := c.mgr.upsertLocked(&next); err != nil {
		backupRestoreErr := error(nil)
		if moveBackups {
			backupRestoreErr = os.Rename(newBackupDir, oldBackupDir)
		}
		dirRestoreErr := os.Rename(dst, d)
		configRestoreErr := SaveServiceSpec(c.paths.ServiceSpec(name), current)
		if backupRestoreErr != nil || dirRestoreErr != nil || configRestoreErr != nil {
			return nil, fmt.Errorf("更新服务目录配置失败: %v；恢复目录/备份/配置失败: %v / %v / %v", err, dirRestoreErr, backupRestoreErr, configRestoreErr)
		}
		return nil, fmt.Errorf("更新服务目录配置失败，已恢复原目录: %w", err)
	}
	for id, receipt := range c.mgr.webBackupReceipts {
		if receipt.service == name && webPathKey(receipt.root) == webPathKey(oldRoot) {
			delete(c.mgr.webBackupReceipts, id)
		}
	}
	return map[string]any{"result": "ok", "from": d, "to": dst}, nil
}

func (c *Connector) ReadFile(name string, p proto.FilePathPayload) (map[string]any, error) {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	target, err := c.resolveFilePath(sup, p.Path, p.Scope)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("文件不存在: %s", p.Path)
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

// DeleteFile 只允许删除服务目录（jar 所在目录/workdir）下的文件，
// 不允许子目录/绝对路径/路径穿越，不允许删除服务正在使用的 jar
func (c *Connector) DeleteFile(name string, p proto.FilePathPayload) (map[string]any, error) {
	if isWebScope(p.Scope) {
		c.mgr.webFilesMu.Lock()
		defer c.mgr.webFilesMu.Unlock()
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	web := isWebScope(p.Scope)
	if !validRelativePath(p.Path) {
		return nil, fmt.Errorf("只能删除服务目录树中的有效文件路径: %q", p.Path)
	}
	base, err := c.serviceScopeDir(sup, p.Scope)
	if err != nil {
		return nil, err
	}
	target, err := containedPath(base, p.Path)
	if err != nil {
		return nil, err
	}
	if !web && isCurrentServiceJar(sup, base, p.Path) {
		return nil, fmt.Errorf("不能删除服务正在使用的 jar（请用更新/回滚替换）")
	}
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, fmt.Errorf("文件不存在: %s", p.Path)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("只能删除普通文件，不支持目录、符号链接或特殊文件")
	}
	if err := os.Remove(target); err != nil {
		return nil, fmt.Errorf("删除失败: %w", err)
	}
	return map[string]any{"result": "ok"}, nil
}

// validFileName 服务目录内的单层文件名：非空、非绝对路径、无穿越、无路径分隔符
func validFileName(s string) bool {
	return validRelativePath(s) && !strings.Contains(s, "/")
}

func isCurrentServiceJar(sup *Supervisor, base, rel string) bool {
	jar := sup.Spec().JarPath
	if jar == "" {
		return false
	}
	if !filepath.IsAbs(jar) {
		jar = filepath.Join(base, jar)
	}
	target := filepath.Join(base, filepath.FromSlash(rel))
	return pathsEqual(filepath.Clean(target), filepath.Clean(jar))
}

// RenameFile 仅限服务目录内重命名；不允许改当前 jar，目标重名拒绝
func (c *Connector) RenameFile(name string, p proto.RenameFilePayload) (map[string]any, error) {
	if isWebScope(p.Scope) {
		c.mgr.webFilesMu.Lock()
		defer c.mgr.webFilesMu.Unlock()
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	web := isWebScope(p.Scope)
	if !validFileName(p.NewName) || !validRelativePath(p.Path) {
		return nil, fmt.Errorf("非法文件名（只能重命名服务目录树中的文件）")
	}
	base, err := c.serviceScopeDir(sup, p.Scope)
	if err != nil {
		return nil, err
	}
	src, err := containedPath(base, p.Path)
	if err != nil {
		return nil, err
	}
	if !web && isCurrentServiceJar(sup, base, p.Path) {
		return nil, fmt.Errorf("不能重命名服务正在使用的 jar")
	}
	dst := filepath.Join(filepath.Dir(src), p.NewName)
	fi, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("文件不存在: %s", p.Path)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("只能重命名普通文件，不支持目录、符号链接或特殊文件")
	}
	if _, err := os.Lstat(dst); err == nil {
		return nil, fmt.Errorf("目标文件名 %s 已存在", p.NewName)
	}
	if err := os.Rename(src, dst); err != nil {
		return nil, fmt.Errorf("重命名失败: %w", err)
	}
	return map[string]any{"result": "ok"}, nil
}

// CreateServiceDir creates one folder below the service's configured file root.
// Parents must already exist, so a typo cannot silently create a directory tree.
func (c *Connector) CreateServiceDir(name, rel string) (map[string]any, error) {
	if !validRelativePath(rel) {
		return nil, fmt.Errorf("非法文件夹路径 %q", rel)
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	base, err := c.serviceBaseDir(sup)
	if err != nil {
		return nil, err
	}
	target, err := containedPath(base, rel)
	if err != nil {
		return nil, err
	}
	parent, err := os.Stat(filepath.Dir(target))
	if err != nil || !parent.IsDir() {
		return nil, fmt.Errorf("上级文件夹不存在: %s", filepath.Dir(rel))
	}
	if _, err := os.Lstat(target); err == nil {
		return nil, fmt.Errorf("目标文件夹或文件已存在: %s", rel)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		return nil, fmt.Errorf("创建文件夹失败: %w", err)
	}
	return map[string]any{"result": "ok", "path": rel}, nil
}

// MoveServiceFile moves one regular file to an existing folder in the same
// service root. It neither overwrites a destination nor moves the running JAR.
func (c *Connector) MoveServiceFile(name string, p proto.MoveFilePayload) (map[string]any, error) {
	if !validRelativePath(p.Path) || (p.Destination != "" && !validRelativePath(p.Destination)) {
		return nil, fmt.Errorf("非法文件或目标文件夹路径")
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	base, err := c.serviceBaseDir(sup)
	if err != nil {
		return nil, err
	}
	src, err := containedPath(base, p.Path)
	if err != nil {
		return nil, err
	}
	if isCurrentServiceJar(sup, base, p.Path) {
		return nil, fmt.Errorf("不能移动服务正在使用的 jar")
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("文件不存在: %s", p.Path)
	}
	if !srcInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("只能移动普通文件，不支持目录、符号链接或特殊文件")
	}
	destDir := base
	if p.Destination != "" {
		destDir, err = containedPath(base, p.Destination)
		if err != nil {
			return nil, err
		}
	}
	destInfo, err := os.Lstat(destDir)
	if err != nil || !destInfo.IsDir() {
		return nil, fmt.Errorf("目标文件夹不存在: %s", p.Destination)
	}
	if p.Destination != "" && destInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("不能移动到符号链接文件夹")
	}
	destRel := filepath.ToSlash(filepath.Join(p.Destination, filepath.Base(src)))
	dst, err := containedPath(base, destRel)
	if err != nil {
		return nil, err
	}
	if pathsEqual(src, dst) {
		return nil, fmt.Errorf("文件已在目标文件夹中")
	}
	if _, err := os.Lstat(dst); err == nil {
		return nil, fmt.Errorf("目标文件已存在: %s", destRel)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.Rename(src, dst); err != nil {
		return nil, fmt.Errorf("移动文件失败: %w", err)
	}
	return map[string]any{"result": "ok", "path": destRel}, nil
}

func (c *Connector) WriteFile(name string, p proto.WriteFilePayload) (map[string]any, error) {
	if isWebScope(p.Scope) {
		c.mgr.webFilesMu.Lock()
		defer c.mgr.webFilesMu.Unlock()
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	target, err := c.resolveFilePath(sup, p.Path, p.Scope)
	if err != nil {
		return nil, err
	}
	backedUp := false
	if _, err := os.Stat(target); err == nil {
		if !filepath.IsAbs(p.Path) {
			if _, err := c.resolveFilePath(sup, p.Path+".bak", p.Scope); err != nil {
				return nil, err
			}
		}
		if err := copyFile(target, target+".bak"); err != nil {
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
