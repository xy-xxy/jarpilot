// Package datadir resolves the shared executable-relative data directory policy.
package datadir

import (
	"fmt"
	"os"
	"path/filepath"
)

// Default honors an explicit environment override. Resolve converts the result
// to an absolute path before a CLI command uses or registers it with a service.
func Default(env, folder string) string {
	if value := os.Getenv(env); value != "" {
		return value
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	result, err := besideExecutable(exe, folder)
	if err != nil {
		return ""
	}
	return result
}

func besideExecutable(exe, folder string) (string, error) {
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(real), folder), nil
}

func Resolve(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("无法确定可执行文件旁的数据目录，请使用 --data-dir 指定")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err == nil && !info.IsDir() {
		return "", fmt.Errorf("数据目录 %s 已是文件：若程序与目录同名，请保留平台发行文件名或将程序改为 .bin 后缀，也可用 --data-dir 指定其它目录", abs)
	}
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("无法访问数据目录: %w", err)
	}
	return abs, nil
}
