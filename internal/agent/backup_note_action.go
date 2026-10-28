package agent

import (
	"fmt"
	"os"
	"path/filepath"

	"jarpilot/internal/proto"
)

func (c *Connector) SetBackupNote(name string, p proto.BackupNotePayload) (map[string]any, error) {
	if !nameRe.MatchString(name) {
		return nil, fmt.Errorf("非法服务名")
	}
	web := isWebScope(p.Scope)
	if p.Scope != "" && !web {
		return nil, fmt.Errorf("未知备份范围 %q", p.Scope)
	}
	if (!web && !backupFileRe.MatchString(p.File)) || (web && !webBackupNameRe.MatchString(p.File)) {
		return nil, fmt.Errorf("非法备份文件名 %q", p.File)
	}
	note, err := cleanBackupNote(p.Note)
	if err != nil {
		return nil, err
	}
	if web {
		c.mgr.webFilesMu.Lock()
		defer c.mgr.webFilesMu.Unlock()
	} else {
		c.mgr.jarFilesMu.Lock()
		defer c.mgr.jarFilesMu.Unlock()
	}
	c.mgr.opMu.Lock()
	defer c.mgr.opMu.Unlock()
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	var dir string
	if web {
		_, dir, err = c.webBackupLocation(name, p.Scope, sup)
	} else {
		dir, err = safeBackupDirectory(c.paths.Base, []string{"backups", name}, false)
	}
	if err != nil {
		return nil, err
	}
	target := filepath.Join(dir, p.File)
	if p.ExpectedPath != "" && (!filepath.IsAbs(p.ExpectedPath) || !pathsEqual(filepath.Clean(p.ExpectedPath), target)) {
		return nil, fmt.Errorf("备份路径已改变，请刷新列表后重试")
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("所选备份不存在或不是普通文件")
	}
	if err := writeBackupNote(dir, p.File, note); err != nil {
		return nil, fmt.Errorf("保存备份备注失败: %w", err)
	}
	return map[string]any{"result": "ok", "file": p.File, "note": note}, nil
}
