//go:build !windows

package logfile

import (
	"fmt"
	"os"
	"syscall"
)

func logFileLinkCount(f *os.File) (uint64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("不支持的文件身份信息")
	}
	return uint64(stat.Nlink), nil
}
