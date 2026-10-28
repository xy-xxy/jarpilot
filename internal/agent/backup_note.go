package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"jarpilot/internal/proto"
)

type backupNoteFile struct {
	Note string `json:"note"`
}

func cleanBackupNote(note string) (string, error) {
	return proto.NormalizeBackupNote(note)
}

func backupNotePath(dir, file string) string {
	return filepath.Join(dir, file+".note.json")
}

func readBackupNote(dir, file string) (string, error) {
	path := backupNotePath(dir, file)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", fmt.Errorf("备份备注文件不是有效普通文件: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var saved backupNoteFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return "", fmt.Errorf("解析备份备注失败: %w", err)
	}
	return cleanBackupNote(saved.Note)
}

func writeBackupNote(dir, file, note string) error {
	note, err := cleanBackupNote(note)
	if err != nil {
		return err
	}
	path := backupNotePath(dir, file)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("备份备注路径不是普通文件")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if note == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(backupNoteFile{Note: note})
	if err != nil {
		return err
	}
	return writeDBConfigAtomic(path, data)
}

func removeBackupNote(dir, file string) {
	_ = os.Remove(backupNotePath(dir, file))
}
