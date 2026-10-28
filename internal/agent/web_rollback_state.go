package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const webRollbackStateName = "rollback-state.json"

// Only the most recent rollback is marked. Older ZIPs remain ordinary history.
type webRollbackState struct {
	Version int       `json:"version"`
	Target  string    `json:"target"`
	Before  string    `json:"before,omitempty"`
	At      time.Time `json:"at"`
}

func loadWebRollbackState(dir string) (*webRollbackState, error) {
	path := filepath.Join(dir, webRollbackStateName)
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > 4096 {
		return nil, fmt.Errorf("前端回滚标识文件不是有效普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, fmt.Errorf("前端回滚标识文件在读取时发生变化")
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return nil, fmt.Errorf("读取前端回滚标识文件失败")
	}
	var state webRollbackState
	if err := json.Unmarshal(data, &state); err != nil || state.Version != 1 || !webBackupNameRe.MatchString(state.Target) || state.Before != "" && !webBackupNameRe.MatchString(state.Before) || state.At.IsZero() {
		return nil, fmt.Errorf("前端回滚标识文件内容无效")
	}
	return &state, nil
}

func saveWebRollbackState(dir string, state webRollbackState) error {
	if state.Version != 1 || !webBackupNameRe.MatchString(state.Target) || state.Before != "" && !webBackupNameRe.MatchString(state.Before) || state.At.IsZero() {
		return fmt.Errorf("前端回滚标识无效")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, webRollbackStateName)
	if before, err := os.Lstat(path); err == nil {
		if !before.Mode().IsRegular() {
			return fmt.Errorf("前端回滚标识文件不是普通文件")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".rollback-state-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Rename(tmp.Name(), path)
}
