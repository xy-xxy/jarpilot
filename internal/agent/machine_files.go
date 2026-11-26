package agent

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"jarpilot/internal/proto"
)

const machineDirectoryPage = 200

func (c *Connector) MachineFileChunk(p proto.FileChunkPayload) (proto.FileChunkResult, error) {
	path, err := machineFilePath(p.Path)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	if p.Offset < 0 || p.Limit < 1 || p.Limit > proto.MaxFileDownloadChunk {
		return proto.FileChunkResult{}, fmt.Errorf("文件分块参数无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	if !info.Mode().IsRegular() {
		return proto.FileChunkResult{}, fmt.Errorf("只能下载普通文件")
	}
	revision := fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
	if p.Revision != "" && p.Revision != revision {
		return proto.FileChunkResult{}, fmt.Errorf("文件在下载期间已变化")
	}
	buf := make([]byte, p.Limit)
	n, readErr := f.ReadAt(buf, p.Offset)
	if readErr != nil && readErr != io.EOF {
		return proto.FileChunkResult{}, readErr
	}
	return proto.FileChunkResult{Data: buf[:n], Size: info.Size(), Revision: revision}, nil
}

// machineFilePath rejects symlinks in every existing component. File operations
// must not escape to another location through a link changed in the tree.
func machineFilePath(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", fmt.Errorf("请输入规范的绝对路径")
	}
	for current := path; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return "", fmt.Errorf("路径不可访问: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("不能访问符号链接路径")
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	return path, nil
}

func machineRegularFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("只能操作普通文件")
	}
	return info, nil
}

func machineBackupFile(path string) error {
	if info, err := os.Lstat(path + ".bak"); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("备份路径不是普通文件")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return copyFile(path, path+".bak")
}

func (c *Connector) MachineFiles(p proto.MachineFilePayload) (map[string]any, error) {
	path, err := machineFilePath(p.Path)
	if err != nil {
		return nil, err
	}
	switch p.Op {
	case "list":
		if p.Offset < 0 || p.Offset > webTreeMaxOffset {
			return nil, fmt.Errorf("目录分页位置无效")
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("路径不是目录")
		}
		// ReadDir returns names in directory order; this page is sorted for display.
		for skipped := 0; skipped < p.Offset; {
			batch, readErr := f.ReadDir(minMachinePage(p.Offset - skipped))
			skipped += len(batch)
			if readErr == io.EOF {
				return map[string]any{"path": path, "files": []proto.FileInfo{}, "next_offset": p.Offset, "more": false}, nil
			}
			if readErr != nil {
				return nil, readErr
			}
		}
		entries, err := f.ReadDir(machineDirectoryPage + 1)
		if err != nil && err != io.EOF {
			return nil, err
		}
		more := len(entries) > machineDirectoryPage
		if more {
			entries = entries[:machineDirectoryPage]
		}
		files := make([]proto.FileInfo, 0, len(entries))
		for _, entry := range entries {
			fi, infoErr := entry.Info()
			if infoErr != nil {
				continue
			}
			files = append(files, proto.FileInfo{Name: entry.Name(), Size: fi.Size(), ModTime: fi.ModTime().Format("2006-01-02 15:04:05"), IsDir: entry.IsDir(), IsLink: entry.Type()&os.ModeSymlink != 0, IsRegular: fi.Mode().IsRegular(), Editable: fi.Mode().IsRegular() && fi.Size() <= maxEditSize})
		}
		sort.Slice(files, func(i, j int) bool {
			if files[i].IsDir != files[j].IsDir {
				return files[i].IsDir
			}
			return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
		})
		return map[string]any{"path": path, "files": files, "next_offset": p.Offset + len(entries), "more": more}, nil
	case "read":
		info, err := machineRegularFile(path)
		if err != nil {
			return nil, err
		}
		if info.Size() > maxEditSize {
			return nil, fmt.Errorf("文件超过 1 MB，请下载后查看")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			return nil, fmt.Errorf("二进制文件请下载后查看")
		}
		return map[string]any{"path": path, "content": string(data)}, nil
	case "write":
		info, err := machineRegularFile(path)
		if err != nil {
			return nil, err
		}
		if info.Size() > maxEditSize || len(p.Content) > maxEditSize || !utf8.ValidString(p.Content) {
			return nil, fmt.Errorf("仅支持编辑不超过 1 MB 的 UTF-8 文本文件")
		}
		if err := machineBackupFile(path); err != nil {
			return nil, fmt.Errorf("备份旧文件失败: %w", err)
		}
		if err := os.WriteFile(path, []byte(p.Content), info.Mode().Perm()); err != nil {
			return nil, err
		}
		return map[string]any{"result": "ok", "backup": path + ".bak"}, nil
	case "rename":
		if _, err := machineRegularFile(path); err != nil {
			return nil, err
		}
		if !validFileName(p.NewName) {
			return nil, fmt.Errorf("新文件名无效")
		}
		dst := filepath.Join(filepath.Dir(path), p.NewName)
		if _, err := os.Lstat(dst); err == nil {
			return nil, fmt.Errorf("目标文件已存在")
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if err := os.Rename(path, dst); err != nil {
			return nil, err
		}
		return map[string]any{"result": "ok", "path": dst}, nil
	case "move":
		info, err := machineRegularFile(path)
		if err != nil {
			return nil, err
		}
		dir, err := machineFilePath(p.Destination)
		if err != nil {
			return nil, err
		}
		dirInfo, err := os.Lstat(dir)
		if err != nil || !dirInfo.IsDir() {
			return nil, fmt.Errorf("目标目录不存在")
		}
		dst := filepath.Join(dir, filepath.Base(path))
		if dst == path {
			return nil, fmt.Errorf("文件已在目标目录")
		}
		if _, err := os.Lstat(dst); err == nil {
			return nil, fmt.Errorf("目标目录已有同名文件")
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if err := os.Link(path, dst); err != nil {
			if err := copyMachineFileExclusive(path, dst, info.Mode().Perm()); err != nil {
				return nil, fmt.Errorf("跨磁盘移动失败: %w", err)
			}
		}
		if err := os.Remove(path); err != nil {
			_ = os.Remove(dst)
			return nil, fmt.Errorf("移除原文件失败: %w", err)
		}
		return map[string]any{"result": "ok", "path": dst}, nil
	case "mkdir":
		// path is the folder to create the new one in.
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("所在目录不存在或不是普通目录")
		}
		if !validFileName(p.NewName) {
			return nil, fmt.Errorf("文件夹名无效")
		}
		dst := filepath.Join(path, p.NewName)
		if err := os.Mkdir(dst, 0o755); err != nil {
			if os.IsExist(err) {
				return nil, fmt.Errorf("已有同名文件或文件夹")
			}
			return nil, err
		}
		return map[string]any{"result": "ok", "path": dst}, nil
	case "rename-dir":
		if err := machineMutableDirectory(path); err != nil {
			return nil, err
		}
		if !validFileName(p.NewName) {
			return nil, fmt.Errorf("新目录名无效")
		}
		dst := filepath.Join(filepath.Dir(path), p.NewName)
		if _, err := os.Lstat(dst); err == nil {
			return nil, fmt.Errorf("目标目录已存在")
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if err := os.Rename(path, dst); err != nil {
			return nil, err
		}
		return map[string]any{"result": "ok", "path": dst}, nil
	case "delete-dir":
		if p.ConfirmPath != path {
			return nil, fmt.Errorf("请确认要删除的完整目录路径")
		}
		if err := machineMutableDirectory(path); err != nil {
			return nil, err
		}
		if err := os.RemoveAll(path); err != nil {
			return nil, err
		}
		return map[string]any{"result": "ok"}, nil
	case "delete":
		if p.ConfirmPath != path {
			return nil, fmt.Errorf("请确认要删除的完整文件路径")
		}
		if _, err := machineRegularFile(path); err != nil {
			return nil, err
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
		return map[string]any{"result": "ok"}, nil
	default:
		return nil, fmt.Errorf("未知机器文件操作")
	}
}

func machineMutableDirectory(path string) error {
	if filepath.Dir(path) == path || filepath.Dir(filepath.Dir(path)) == filepath.Dir(path) {
		return fmt.Errorf("不能修改磁盘根目录或顶层系统目录")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("目标不是普通目录")
	}
	return nil
}

func copyMachineFileExclusive(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	return nil
}

func minMachinePage(n int) int {
	if n > machineDirectoryPage {
		return machineDirectoryPage
	}
	return n
}

// PutMachineFile uploads a file into an existing machine directory. The target
// must be an absolute regular-file path; replacing an existing file is explicit.
func (c *Connector) PutMachineFile(p proto.PutFilePayload, downloaders ...fileDownloader) (map[string]any, error) {
	if !filepath.IsAbs(p.Path) || filepath.Clean(p.Path) != p.Path || !validFileName(filepath.Base(p.Path)) {
		return nil, fmt.Errorf("目标必须是现有目录下的规范绝对文件路径")
	}
	parent, err := machineFilePath(filepath.Dir(p.Path))
	if err != nil {
		return nil, err
	}
	parentInfo, err := os.Lstat(parent)
	if err != nil || !parentInfo.IsDir() {
		return nil, fmt.Errorf("目标目录不存在")
	}
	var original os.FileInfo
	if info, statErr := os.Lstat(p.Path); statErr == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("目标不是普通文件")
		}
		if !p.Replace {
			return nil, fmt.Errorf("目标文件已存在，请勾选覆盖同名文件")
		}
		original = info
	} else if !os.IsNotExist(statErr) {
		return nil, statErr
	}
	staged, err := os.CreateTemp(parent, ".jarpilot-upload-*.jptmp")
	if err != nil {
		return nil, err
	}
	stagedPath := staged.Name()
	if err := staged.Close(); err != nil {
		_ = os.Remove(stagedPath)
		return nil, err
	}
	defer os.Remove(stagedPath)
	if err := c.downloadPayload(p.FileID, stagedPath, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}
	if _, err := machineFilePath(parent); err != nil {
		return nil, err
	}
	if original != nil {
		current, err := os.Lstat(p.Path)
		if err != nil || !os.SameFile(original, current) {
			return nil, fmt.Errorf("目标文件在上传期间已变化，请重试")
		}
		if err := os.Chmod(stagedPath, original.Mode().Perm()); err != nil {
			return nil, err
		}
		if err := machineBackupFile(p.Path); err != nil {
			return nil, fmt.Errorf("备份旧文件失败: %w", err)
		}
	} else {
		if _, err := os.Lstat(p.Path); err == nil {
			return nil, fmt.Errorf("目标文件在上传期间已创建，请重试")
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if err := os.Chmod(stagedPath, 0o644); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(stagedPath, p.Path); err != nil {
		if original == nil {
			return nil, fmt.Errorf("安装文件失败: %w", err)
		}
		if removeErr := os.Remove(p.Path); removeErr != nil {
			return nil, fmt.Errorf("替换文件失败: %w", err)
		}
		if renameErr := os.Rename(stagedPath, p.Path); renameErr != nil {
			_ = copyFile(p.Path+".bak", p.Path)
			return nil, fmt.Errorf("替换文件失败，已尝试恢复备份: %w", renameErr)
		}
	}
	return map[string]any{"result": "ok", "path": p.Path, "replaced": original != nil}, nil
}
