package agent

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"jarpilot/internal/proto"
)

const webTreeDirectoryLimit = 1000
const webTreeMaxOffset = 1000000

// ListFileTree reads one directory only. Opening children is a separate request,
// so deep trees do not require unbounded recursive scans or silently lose depth.
func (c *Connector) ListFileTree(name string, p proto.FilePathPayload) (map[string]any, error) {
	if p.Offset < 0 || p.Offset > webTreeMaxOffset {
		return nil, fmt.Errorf("目录分页位置必须在 0 到 %d 之间", webTreeMaxOffset)
	}
	if p.Scope != "" && !isWebScope(p.Scope) {
		return nil, fmt.Errorf("未知文件树操作范围 %q", p.Scope)
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	configured, err := c.serviceScopeDir(sup, p.Scope)
	if err != nil {
		return nil, err
	}
	return listDirectoryTree(configured, p, isWebScope(p.Scope))
}

// listDirectoryTree is shared by service web roots and proxy configuration
// roots. It never chooses a root from request fields and reads one level only.
func listDirectoryTree(configured string, p proto.FilePathPayload, allowMissingRoot bool) (map[string]any, error) {
	if p.Offset < 0 || p.Offset > webTreeMaxOffset {
		return nil, fmt.Errorf("目录分页位置必须在 0 到 %d 之间", webTreeMaxOffset)
	}
	root, err := resolveExistingPath(configured)
	if err != nil {
		return nil, err
	}
	dir := root
	if p.Path != "" {
		dir, err = containedPath(root, p.Path)
		if err != nil {
			return nil, err
		}
	}
	files := []proto.FileInfo{}
	result := map[string]any{"files": files, "tree": true, "path": p.Path, "limited": false, "limit": webTreeDirectoryLimit, "offset": p.Offset, "next_offset": p.Offset}
	before, err := os.Lstat(dir)
	if os.IsNotExist(err) && p.Path == "" && allowMissingRoot {
		return result, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取目录失败: %w", err)
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("只能展开普通目录，不能展开符号链接或文件")
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(before, opened) {
		return nil, fmt.Errorf("目录在读取期间发生变化，请重试")
	}
	for skipped := 0; skipped < p.Offset; {
		count := p.Offset - skipped
		if count > webTreeDirectoryLimit {
			count = webTreeDirectoryLimit
		}
		entries, readErr := f.ReadDir(count)
		skipped += len(entries)
		if readErr == io.EOF {
			return result, nil
		}
		if readErr != nil {
			return nil, fmt.Errorf("读取目录分页失败: %w", readErr)
		}
	}
	entries, err := f.ReadDir(webTreeDirectoryLimit + 1)
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("读取目录失败: %w", err)
	}
	if len(entries) > webTreeDirectoryLimit {
		result["limited"] = true
		entries = entries[:webTreeDirectoryLimit]
	}
	result["next_offset"] = p.Offset + len(entries)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jptmp") || entry.Name() == ".jpup.zip" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("读取目录项 %s 失败: %w", entry.Name(), err)
		}
		rel := entry.Name()
		if p.Path != "" {
			rel = p.Path + "/" + entry.Name()
		}
		files = append(files, proto.FileInfo{Name: rel, Size: info.Size(), ModTime: info.ModTime().Format("2006-01-02 15:04:05"),
			IsDir: info.IsDir(), IsLink: info.Mode()&os.ModeSymlink != 0, IsRegular: info.Mode().IsRegular(),
			Editable: info.Mode().IsRegular() && info.Size() <= maxEditSize && validRelativePath(rel)})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].IsDir != files[j].IsDir {
			return files[i].IsDir
		}
		return files[i].Name < files[j].Name
	})
	result["files"] = files
	return result, nil
}
