package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

func dbConfigWritableTarget(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("数据库配置路径必须是普通文件，不能是目录或符号链接")
	}
	return nil
}

// Keep the previous credential file intact until the complete replacement is
// written and synced. No truncate/remove step can destroy a working connection.
func writeDBConfigAtomic(path string, data []byte) error {
	if err := dbConfigWritableTarget(path); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".dbconns-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		if err := dbConfigWritableTarget(path); err != nil {
			return err
		}
		err = os.Rename(file.Name(), path)
		if err == nil || runtime.GOOS != "windows" || attempt >= 9 {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
