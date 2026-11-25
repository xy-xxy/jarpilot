package agent

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const (
	removeScanEntries = 200000
	removeScanTime    = 3 * time.Second
)

// RemovePlan lists what belongs to a service on disk. Only trees the Agent owns
// by construction (named after the service below its data directory), the
// service's own JAR and its web directories can be removed; anything else is
// listed as blocked so that the operator knows it stays.
func (c *Connector) RemovePlan(name string) (*proto.RemovePlan, error) {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	spec := sup.Spec()
	base, err := resolveExistingPath(c.paths.Base)
	if err != nil {
		return nil, err
	}
	plan := &proto.RemovePlan{Items: []proto.RemoveItem{}}
	add := func(id, label, path, blocked string) {
		plan.Items = append(plan.Items, proto.RemoveItem{ID: id, Label: label, Path: path, Blocked: blocked})
	}

	appDir := filepath.Join(base, "apps", name)
	usesAppDir := false
	for _, path := range specPaths(spec) {
		usesAppDir = usesAppDir || pathInside(appDir, path)
	}
	if usesAppDir && exists(appDir) {
		data := programData(spec, appDir)
		label := "程序目录（程序、配置、日志等全部内容）"
		if data != "" {
			label = "程序目录（含" + data + "，删除后无法恢复）"
		}
		add("program", label, appDir, c.treeBlocked(name, appDir))
		plan.Items[len(plan.Items)-1].Data = data != ""
	}
	if spec.Container != nil {
		plan.Items = append(plan.Items, c.containerRemoveItems(spec)...)
	}
	switch {
	case spec.Kind == "nacos" || spec.Kind == "tomcat":
		if !usesAppDir && spec.WorkDir != "" {
			add("external", "安装目录", spec.WorkDir, "不是由 JarPilot 部署的目录，请在机器上手工处理")
		}
	case spec.JarPath != "" && !pathInside(appDir, spec.JarPath) && exists(spec.JarPath):
		add("jar", "JAR 文件（只删除这一个文件，同目录其它文件保留）", spec.JarPath, c.fileBlocked(name, spec.JarPath))
	case len(spec.Exec) > 0 && filepath.IsAbs(spec.Exec[0]) && !pathInside(appDir, spec.Exec[0]):
		add("external", "启动程序", spec.Exec[0], "不是由 JarPilot 部署的程序，可能与其它软件共用，请在机器上手工处理")
	}
	owned := map[string]bool{}
	for _, root := range []string{"storage", "cache"} {
		dir := filepath.Join(base, root, name)
		if exists(dir) {
			owned[webPathKey(dir)] = true
			add("data-"+root, "持久化数据（删除后无法恢复）", dir, c.treeBlocked(name, dir))
			plan.Items[len(plan.Items)-1].Data = true
		}
	}
	if dir := serviceDataDir(spec); dir != "" && !pathInside(appDir, dir) {
		if resolved, err := resolveExistingPath(dir); err == nil && !owned[webPathKey(resolved)] && exists(dir) {
			add("custom-data", "自定义数据目录", dir, "部署时另行指定的目录，可能与其它程序共用，请在机器上手工处理")
		}
	}
	for i, dir := range spec.WebDirs {
		if pathInside(appDir, dir) || !exists(dir) {
			continue
		}
		add("web-"+strconv.Itoa(i), "前端目录", dir, c.treeBlocked(name, dir))
	}
	if dir := filepath.Join(base, "backups", name); exists(dir) {
		add("backups", "历史版本备份（JAR 与前端）", dir, c.treeBlocked(name, dir))
	}
	// A service of that name would share the Agent's own log files.
	if path := filepath.Join(base, "logs", name+".log"); name != "agent" && name != "agent-upgrade" && (exists(path) || exists(path+".1")) {
		add("logs", "服务日志", path, "")
	}

	hash := sha256.New()
	deadline := time.Now().Add(removeScanTime)
	for i := range plan.Items {
		item := &plan.Items[i]
		fmt.Fprintf(hash, "%q%q%q\n", item.ID, item.Path, item.Blocked)
		if containerRemoveItem(item.ID) {
			continue
		}
		if item.ID == "logs" {
			for _, path := range []string{item.Path, item.Path + ".1"} {
				if info, err := os.Lstat(path); err == nil {
					item.Files, item.Bytes = item.Files+1, item.Bytes+info.Size()
				}
			}
			continue
		}
		if item.Blocked == "" {
			item.Files, item.Bytes, item.Partial = measureTree(item.Path, deadline)
		}
	}
	plan.Revision = hex.EncodeToString(hash.Sum(nil))
	return plan, nil
}

// RemoveService removes the service definition and, if items of the current
// plan were selected, their files. The process is stopped first; if that fails
// nothing is deleted.
func (c *Connector) RemoveService(name string, p proto.RemovePayload) (map[string]any, error) {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	sp := sup.Spec()
	if sp.Container != nil {
		sup.adoptContainer() // so that one running unsupervised is stopped as well
	}
	if len(p.Items) == 0 {
		if err := c.mgr.Remove(name); err != nil {
			return nil, err
		}
		return map[string]any{"result": "ok"}, nil
	}
	plan, err := c.RemovePlan(name)
	if err != nil {
		return nil, err
	}
	if plan.Revision != p.Revision {
		return nil, fmt.Errorf("服务的文件位置已变化，请重新打开删除窗口确认")
	}
	byID := map[string]proto.RemoveItem{}
	for _, item := range plan.Items {
		byID[item.ID] = item
	}
	var selected []proto.RemoveItem
	for _, id := range p.Items {
		item, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("没有可删除的项目 %q", id)
		}
		if item.Blocked != "" {
			return nil, fmt.Errorf("%s 不能删除：%s", item.Path, item.Blocked)
		}
		delete(byID, id)
		if item.ID == "container" { // before the volumes and images it uses
			selected = append([]proto.RemoveItem{item}, selected...)
		} else {
			selected = append(selected, item)
		}
	}
	if err := c.mgr.Remove(name); err != nil {
		return nil, err
	}
	removed, failed := []string{}, []map[string]string{}
	for _, item := range selected {
		var err error
		if sp.Container != nil && containerRemoveItem(item.ID) {
			err = c.removeContainerItem(sp, item.ID)
		} else if item.ID == "logs" {
			for _, path := range []string{item.Path, item.Path + ".1"} {
				if e := retryWindows(func() error { return removeFile(path) }); e != nil {
					err = e
				}
			}
		} else {
			err = removeTree(item.Path)
		}
		if err != nil {
			log.Printf("删除服务 %s 的文件 %s 失败: %v", name, item.Path, err)
			failed = append(failed, map[string]string{"path": item.Path, "error": err.Error()})
			continue
		}
		log.Printf("已删除服务 %s 的文件 %s", name, item.Path)
		removed = append(removed, item.Path)
	}
	return map[string]any{"result": "ok", "removed": removed, "failed": failed}, nil
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// removeTree renames path away before deleting it, so that a tree still in use
// (Windows) or on a mount point is left complete instead of half deleted.
func removeTree(path string) error {
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	// The prefix lets startup cleanup finish an interrupted removal in apps/.
	trash := filepath.Join(filepath.Dir(path), ".tmp-removed-"+hex.EncodeToString(raw))
	if err := retryWindows(func() error { return os.Rename(path, trash) }); err != nil {
		return err
	}
	if err := retryWindows(func() error { return os.RemoveAll(trash) }); err != nil {
		return fmt.Errorf("已移到 %s，但未能全部删除: %w", trash, err)
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// pathInside compares real paths, so links and letter case cannot hide that
// path belongs to dir. Unresolvable paths are compared as written.
func pathInside(dir, path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	if resolved, err := resolveExistingPath(dir); err == nil {
		dir = resolved
	}
	if resolved, err := resolveExistingPath(path); err == nil {
		path = resolved
	}
	return webPathContains(dir, path)
}

// specPaths returns every absolute path a service definition refers to.
func specPaths(spec *ServiceSpec) []string {
	var paths []string
	add := func(values ...string) {
		for _, value := range values {
			if filepath.IsAbs(value) {
				paths = append(paths, value)
			}
		}
	}
	add(spec.JarPath, spec.WorkDir, spec.JavaHome)
	add(spec.Exec...)
	add(spec.Args...)
	add(spec.WebDirs...)
	for _, value := range spec.Env {
		add(value)
	}
	for _, option := range append(append([]string{}, spec.JvmOpts...), spec.Args...) {
		if _, value, ok := strings.Cut(option, "="); ok {
			for _, part := range strings.Split(value, ",") {
				add(strings.TrimPrefix(part, "file:"))
			}
		}
		// -javaagent:/path, -Xloggc:/path
		if _, value, ok := strings.Cut(option, ":"); ok {
			add(value)
		}
	}
	return paths
}

// programData names the data a service keeps inside its program directory.
func programData(spec *ServiceSpec, appDir string) string {
	if spec.Kind == "nacos" {
		data := filepath.Join(spec.WorkDir, "data")
		if pathInside(appDir, data) && exists(filepath.Join(data, "derby-data")) {
			return " Nacos 内置数据库"
		}
		if pathInside(appDir, data) && exists(data) {
			return " Nacos 的 data 目录"
		}
	}
	if dir := serviceDataDir(spec); dir != "" && pathInside(appDir, dir) && exists(dir) {
		return "持久化数据"
	}
	if spec.Container != nil {
		for _, value := range spec.Container.Mounts {
			if strings.HasPrefix(value, "./") {
				return "挂载到容器的文件和数据"
			}
		}
	}
	return ""
}

// serviceDataDir returns the data directory a cache or storage service uses.
func serviceDataDir(spec *ServiceSpec) string {
	switch {
	case (spec.Kind == "minio" || spec.Kind == "rustfs") && len(spec.Exec) > 1:
		if dir := spec.Exec[len(spec.Exec)-1]; filepath.IsAbs(dir) {
			return dir
		}
	case spec.Kind == "redis" && len(spec.Exec) > 1:
		data, err := os.ReadFile(spec.Exec[1])
		if err != nil || len(data) > maxEditSize {
			return ""
		}
		dir := ""
		for _, line := range bytes.Split(data, []byte("\n")) {
			fields := strings.SplitN(strings.TrimSpace(string(line)), " ", 2)
			if len(fields) == 2 && strings.EqualFold(fields[0], "dir") {
				dir = strings.TrimSpace(fields[1])
				if unquoted, err := strconv.Unquote(dir); err == nil {
					dir = unquoted
				}
			}
		}
		if filepath.IsAbs(dir) {
			return dir
		}
	}
	return ""
}

func (c *Connector) fileBlocked(name, path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return "无法读取: " + err.Error()
	}
	if !info.Mode().IsRegular() {
		return "不是普通文件（例如符号链接），请在机器上手工处理"
	}
	for _, other := range c.mgr.AllSpecs() {
		if other.Name == name {
			continue
		}
		for _, used := range specPaths(other) {
			if pathInside(path, used) {
				return "服务 " + other.Name + " 正在使用"
			}
		}
	}
	return ""
}

// treeBlocked explains why a directory must not be deleted, or returns "".
func (c *Connector) treeBlocked(name, dir string) string {
	info, err := os.Lstat(dir)
	if err != nil {
		return "无法读取: " + err.Error()
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "不是普通目录（例如符号链接），请在机器上手工处理"
	}
	real, err := resolveExistingPath(dir)
	if err != nil {
		return "无法读取: " + err.Error()
	}
	base, err := resolveExistingPath(c.paths.Base)
	if err != nil {
		return "无法读取: " + err.Error()
	}
	own := false
	for _, root := range []string{"apps", "storage", "cache", "backups"} {
		own = own || webPathContains(filepath.Join(base, root, name), real)
	}
	if !own {
		if webPathContains(base, real) {
			return "位于 Agent 数据目录内，请在机器上手工处理"
		}
		if systemDirectory(runtime.GOOS, real) {
			return "系统目录或层级过浅，请在机器上手工处理"
		}
	}
	protected := []string{base}
	if exe, err := os.Executable(); err == nil {
		protected = append(protected, exe)
	}
	if home, err := os.UserHomeDir(); err == nil {
		protected = append(protected, home)
	}
	for _, path := range protected {
		if pathInside(real, path) {
			return "包含 Agent 自身或用户主目录，请在机器上手工处理"
		}
	}
	for _, other := range c.mgr.AllSpecs() {
		if other.Name == name {
			continue
		}
		for _, used := range specPaths(other) {
			if pathInside(real, used) {
				return "服务 " + other.Name + " 正在使用其中的文件"
			}
		}
		for _, web := range other.WebDirs {
			if pathInside(web, real) {
				return "位于服务 " + other.Name + " 的前端目录内"
			}
		}
	}
	if c.cfg != nil && c.cfg.Nginx != nil {
		proxy := c.cfg.Nginx.Resolved()
		for _, used := range []string{proxy.Bin, proxy.Prefix, proxy.ConfDir, proxy.ConfFile} {
			if pathInside(real, used) {
				return "反向代理正在使用其中的文件"
			}
		}
	}
	return ""
}

// systemDirectory rejects roots, shallow directories and system locations. It
// errs on the side of leaving a directory to the operator.
func systemDirectory(goos, path string) bool {
	if goos == "windows" {
		path = strings.ReplaceAll(path, `\`, "/")
		if len(path) > 1 && path[1] == ':' {
			path = path[2:]
		}
	}
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	if goos == "darwin" && len(parts) > 0 && parts[0] == "private" {
		parts = parts[1:]
	}
	if len(parts) < 2 {
		return true
	}
	first, second, depth := strings.ToLower(parts[0]), strings.ToLower(parts[1]), 2
	if goos == "windows" {
		switch first {
		case "windows", "program files", "program files (x86)", "programdata", "$recycle.bin", "system volume information":
			return true
		case "users":
			depth = 3
		}
		return len(parts) < depth
	}
	switch first {
	case "bin", "boot", "dev", "etc", "lib", "lib32", "lib64", "proc", "run", "sbin", "sys", "system", "library", "applications":
		return true
	case "usr":
		// e.g. /usr/share/nginx/html, /usr/local/nginx/html
		if second != "share" && second != "local" {
			return true
		}
		depth = 4
	case "var":
		depth = 3
		if second == "lib" {
			depth = 4
		}
	case "home", "users", "mnt", "media", "volumes":
		depth = 3
	}
	return len(parts) < depth
}

func measureTree(root string, deadline time.Time) (files int, size int64, partial bool) {
	entries := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			partial = true
			return nil
		}
		if entries++; entries > removeScanEntries || entries%256 == 0 && time.Now().After(deadline) {
			partial = true
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		files++
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	return files, size, partial
}
