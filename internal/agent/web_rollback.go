package agent

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const (
	webRollbackMaxEntries = archiveMaxEntries
	webRollbackMaxBytes   = archiveMaxBytes
)

// RollbackWebDir replaces the whole configured web root with one managed ZIP.
// All validation and extraction happen before the current root is moved away.
func (c *Connector) RollbackWebDir(name string, p proto.WebRollbackPayload) (map[string]any, error) {
	if !isWebScope(p.Scope) || !webBackupNameRe.MatchString(p.File) || p.ExpectedPath == "" {
		return nil, fmt.Errorf("请选择有效的前端目录和备份文件")
	}
	note, err := cleanBackupNote(p.Note)
	if err != nil {
		return nil, err
	}
	c.mgr.webFilesMu.Lock()
	defer c.mgr.webFilesMu.Unlock()
	c.mgr.opMu.Lock()
	defer c.mgr.opMu.Unlock()
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	defer sup.InvalidateFileTimes()
	root, dir, err := c.webBackupLocation(name, p.Scope, sup)
	if err != nil {
		return nil, err
	}
	selected := filepath.Join(dir, p.File)
	if !filepath.IsAbs(p.ExpectedPath) || !pathsEqual(filepath.Clean(p.ExpectedPath), selected) {
		return nil, fmt.Errorf("备份路径已改变，请刷新列表后重试")
	}
	before, err := os.Lstat(selected)
	if err != nil || !before.Mode().IsRegular() {
		return nil, fmt.Errorf("所选前端备份不存在或不是普通文件")
	}
	archive, err := os.Open(selected)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	opened, err := archive.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, fmt.Errorf("前端备份在读取期间发生变化")
	}
	reader, err := zip.NewReader(archive, opened.Size())
	if err != nil {
		return nil, fmt.Errorf("所选前端备份不是有效 ZIP: %w", err)
	}
	stage, err := os.MkdirTemp(filepath.Dir(root), ".jarpilot-web-rollback-*")
	if err != nil {
		return nil, fmt.Errorf("创建回滚临时目录失败: %w", err)
	}
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stage)
		}
	}()
	count, err := extractWebRollbackZip(reader, stage)
	if err != nil {
		return nil, fmt.Errorf("校验或解压前端备份失败: %w", err)
	}
	current, currentErr := os.Lstat(root)
	if currentErr != nil && !os.IsNotExist(currentErr) {
		return nil, currentErr
	}
	if currentErr == nil && (!current.IsDir() || current.Mode()&os.ModeSymlink != 0) {
		return nil, fmt.Errorf("前端根目录已变成非普通目录，已取消回滚")
	}
	currentExists := currentErr == nil
	mode := os.FileMode(0o755)
	if currentExists {
		mode = current.Mode().Perm()
	}
	if err := os.Chmod(stage, mode); err != nil {
		return nil, err
	}
	var previous *webBackupInfo
	if currentExists {
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			var random [8]byte
			if _, err := rand.Read(random[:]); err != nil {
				return nil, err
			}
			backup, _, err := writeWebBackupZip(root, dir, time.Now(), random[:])
			if err != nil {
				return nil, fmt.Errorf("回滚前备份当前前端目录失败，未修改目录: %w", err)
			}
			if err := writeBackupNote(dir, backup.File, note); err != nil {
				_ = os.Remove(backup.Path)
				return nil, fmt.Errorf("保存回滚前备份备注失败，未修改目录: %w", err)
			}
			backup.Note = note
			previous = &backup
		}
	}
	if now, err := os.Lstat(selected); err != nil || !os.SameFile(before, now) || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return nil, fmt.Errorf("所选前端备份在回滚前发生变化")
	}
	if currentExists {
		if now, err := os.Lstat(root); err != nil || !os.SameFile(current, now) {
			return nil, fmt.Errorf("前端根目录在回滚前发生变化")
		}
	}
	var displaced string
	if currentExists {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		displaced = root + ".jarpilot-old-" + hex.EncodeToString(random[:])
		if _, err := os.Lstat(displaced); !os.IsNotExist(err) {
			return nil, fmt.Errorf("临时目录名称冲突或无法检查")
		}
		if err := os.Rename(root, displaced); err != nil {
			return nil, fmt.Errorf("暂存当前前端目录失败: %w", err)
		}
	}
	if err := os.Rename(stage, root); err != nil {
		if displaced != "" {
			if restoreErr := os.Rename(displaced, root); restoreErr != nil {
				removeStage = false
				return nil, fmt.Errorf("应用备份失败: %v；恢复原目录也失败: %v；原目录保留在 %s，解压目录保留在 %s", err, restoreErr, displaced, stage)
			}
		}
		return nil, fmt.Errorf("应用备份失败，原目录已保留: %w", err)
	}
	removeStage = false
	for id, receipt := range c.mgr.webBackupReceipts {
		if receipt.service == name && webPathKey(receipt.root) == webPathKey(root) {
			delete(c.mgr.webBackupReceipts, id)
		}
	}
	result := map[string]any{"result": "ok", "restored": p.File, "path": root, "files": count, "before_backup": previous}
	var warnings []string
	if displaced != "" {
		if err := os.RemoveAll(displaced); err != nil {
			warnings = append(warnings, "清理旧前端目录失败: "+err.Error())
		}
	}
	if previous != nil {
		if err := pruneWebBackups(dir, previous.File, p.File); err != nil {
			warnings = append(warnings, "清理旧备份失败: "+err.Error())
		}
	}
	marker := webRollbackState{Version: 1, Target: p.File, At: time.Now().UTC()}
	if previous != nil {
		marker.Before = previous.File
	}
	if err := saveWebRollbackState(dir, marker); err != nil {
		warnings = append(warnings, "保存回滚标识失败: "+err.Error())
	}
	if len(warnings) > 0 {
		result["warning"] = strings.Join(warnings, "；")
	}
	return result, nil
}

type webRollbackLimitWriter struct {
	writer    io.Writer
	remaining *int64
}

func (w webRollbackLimitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > *w.remaining {
		return 0, fmt.Errorf("前端备份解压大小超过限制")
	}
	n, err := w.writer.Write(p)
	*w.remaining -= int64(n)
	return n, err
}

func extractWebRollbackZip(archive *zip.Reader, stage string) (int, error) {
	if len(archive.File) == 0 {
		return 0, fmt.Errorf("前端备份为空，拒绝清空当前目录")
	}
	if len(archive.File) > webRollbackMaxEntries {
		return 0, fmt.Errorf("前端备份文件条目过多")
	}
	seen := make(map[string]bool, len(archive.File))
	remaining, count := webRollbackMaxBytes, 0
	for _, entry := range archive.File {
		isDir := entry.FileInfo().IsDir()
		rel := strings.TrimSuffix(entry.Name, "/")
		if !validRelativePath(rel) || seen[rel] || entry.Mode()&os.ModeSymlink != 0 || (!isDir && !entry.Mode().IsRegular()) {
			return 0, fmt.Errorf("前端备份包含非法、重复或不支持的条目 %q", entry.Name)
		}
		seen[rel] = true
		if entry.UncompressedSize64 > uint64(remaining) {
			return 0, fmt.Errorf("前端备份解压大小超过限制")
		}
		target, err := containedPath(stage, rel)
		if err != nil {
			return 0, err
		}
		if isDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return 0, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return 0, err
		}
		input, err := entry.Open()
		if err != nil {
			return 0, err
		}
		mode := entry.Mode().Perm() & 0o777
		if mode == 0 {
			mode = 0o644
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			input.Close()
			return 0, err
		}
		n, copyErr := io.Copy(webRollbackLimitWriter{writer: output, remaining: &remaining}, input)
		closeInputErr, closeOutputErr := input.Close(), output.Close()
		if copyErr != nil || closeInputErr != nil || closeOutputErr != nil || n != int64(entry.UncompressedSize64) {
			return 0, fmt.Errorf("前端备份文件 %q 解压或校验失败: %v %v %v", rel, copyErr, closeInputErr, closeOutputErr)
		}
		count++
	}
	return count, nil
}
