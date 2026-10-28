package agent

import (
	"fmt"
	"os"
	"path/filepath"

	"jarpilot/internal/proto"
)

// DeleteBackup removes one generated archive from its service's backup directory.
// ExpectedPath is only a stale-view guard; it is never used as the delete target.
func (c *Connector) DeleteBackup(name string, p proto.DeleteBackupPayload) (map[string]any, error) {
	web := isWebScope(p.Scope)
	if p.Scope != "" && !web {
		return nil, fmt.Errorf("未知备份范围 %q", p.Scope)
	}
	if p.File == "" {
		return nil, fmt.Errorf("缺少备份文件名")
	}
	if (!web && !backupFileRe.MatchString(p.File)) || (web && !webBackupNameRe.MatchString(p.File)) {
		return nil, fmt.Errorf("非法备份文件名 %q", p.File)
	}
	if web {
		c.mgr.webFilesMu.Lock()
		defer c.mgr.webFilesMu.Unlock()
	} else {
		c.mgr.jarFilesMu.Lock()
		defer c.mgr.jarFilesMu.Unlock()
	}
	// Configuration changes take opMu but never either file mutex. Keep references
	// stable through the final remove without holding Manager.mu during filesystem IO.
	c.mgr.opMu.Lock()
	defer c.mgr.opMu.Unlock()
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	resolveDir := func() (string, error) {
		if web {
			_, dir, err := c.webBackupLocation(name, p.Scope, sup)
			return dir, err
		}
		if !nameRe.MatchString(name) {
			return "", fmt.Errorf("非法服务名")
		}
		return safeBackupDirectory(c.paths.Base, []string{"backups", name}, false)
	}
	dir, err := resolveDir()
	if err != nil {
		return nil, err
	}
	target := filepath.Join(dir, p.File)
	if p.ExpectedPath != "" && (!filepath.IsAbs(p.ExpectedPath) || !pathsEqual(filepath.Clean(p.ExpectedPath), target)) {
		return nil, fmt.Errorf("备份路径已改变，请刷新备份列表后重试")
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("备份文件不存在: %s", p.File)
	}
	if err != nil {
		return nil, fmt.Errorf("读取备份文件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("只能删除普通备份文件，不能删除符号链接、目录或特殊文件")
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if err := c.rejectLiveJarBackup(target, info); err != nil {
		return nil, err
	}
	// Recheck both the owned directory chain and the candidate after reference
	// inspection, detecting ordinary external path replacements before deletion.
	currentDir, err := resolveDir()
	if err != nil || !pathsEqual(currentDir, dir) {
		return nil, fmt.Errorf("备份目录在检查期间改变，已取消删除")
	}
	currentDirInfo, dirErr := os.Lstat(dir)
	current, fileErr := os.Lstat(target)
	if dirErr != nil || fileErr != nil || !currentDirInfo.IsDir() || !os.SameFile(dirInfo, currentDirInfo) || !current.Mode().IsRegular() || !os.SameFile(info, current) {
		return nil, fmt.Errorf("备份文件在检查期间改变，已取消删除")
	}
	if err := os.Remove(target); err != nil {
		return nil, fmt.Errorf("删除备份失败: %w", err)
	}
	removeBackupNote(dir, p.File)
	if web {
		for id, receipt := range c.mgr.webBackupReceipts {
			if receipt.backup != nil && pathsEqual(receipt.backup.Path, target) {
				delete(c.mgr.webBackupReceipts, id)
			}
		}
	}
	return map[string]any{"result": "ok", "file": p.File, "scope": p.Scope}, nil
}

func (c *Connector) rejectLiveJarBackup(target string, backup os.FileInfo) error {
	for _, spec := range c.mgr.AllSpecs() {
		if spec.JarPath == "" {
			continue
		}
		configured, err := resolveExistingPath(spec.JarPath)
		if err != nil {
			return fmt.Errorf("无法确认服务 %s 当前 JAR 路径，已取消删除: %w", spec.Name, err)
		}
		if pathsEqual(filepath.Clean(configured), target) {
			return fmt.Errorf("备份正在被服务 %s 用作当前 JAR，不能删除", spec.Name)
		}
		current, err := os.Stat(spec.JarPath)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("无法检查服务 %s 当前 JAR，已取消删除: %w", spec.Name, err)
		}
		if os.SameFile(backup, current) {
			return fmt.Errorf("备份与服务 %s 当前 JAR 是同一文件，不能删除", spec.Name)
		}
	}
	return nil
}
