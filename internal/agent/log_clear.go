package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"jarpilot/internal/proto"
)

// ResolveLogFile confines a log to its configured root and refuses leaf symlinks
// and special files. A missing log is a valid, empty log; it is never created here.
func ResolveLogFile(base, name string) (string, error) {
	target, err := containedPath(base, name)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return target, nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("只能操作普通日志文件，不能使用目录或符号链接")
	}
	return target, nil
}

// TruncateLogFile preserves the inode and any append descriptors held by running
// services. Open without O_TRUNC so identity can be checked before clearing it.
func TruncateLogFile(base, name string) error {
	target, err := ResolveLogFile(base, name)
	if err != nil {
		return err
	}
	before, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_WRONLY, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return fmt.Errorf("日志文件在操作期间发生变化，拒绝清空")
	}
	if _, err := ResolveLogFile(base, name); err != nil {
		return err
	}
	current, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(current, opened) {
		return fmt.Errorf("日志文件在操作期间发生变化，拒绝清空")
	}
	links, err := logFileLinkCount(f)
	if err != nil {
		return fmt.Errorf("无法确认日志文件硬链接数量，拒绝清空: %w", err)
	}
	if links != 1 {
		return fmt.Errorf("日志文件存在多个硬链接或链接数量异常，拒绝清空以保护其它文件")
	}
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("清空日志失败: %w", err)
	}
	return f.Close()
}

func clearableCustomLog(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	switch filepath.Ext(base) {
	case ".jar", ".war", ".class", ".yaml", ".yml", ".json", ".properties", ".xml", ".conf", ".ini", ".toml", ".cfg", ".exe", ".dll", ".so", ".sh", ".bat", ".cmd":
		return false
	}
	for _, ext := range []string{".log", ".out", ".err"} {
		if strings.HasSuffix(base, ext) || strings.Contains(base, ext+".") {
			return true
		}
	}
	return false
}

func (c *Connector) ClearLogs(name string, p proto.LogsPayload) error {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return err
	}
	base, file := c.paths.LogsDir(), name+".log"
	if p.File != "" {
		if !clearableCustomLog(p.File) {
			return fmt.Errorf("仅支持清空 .log/.out/.err 日志及其轮转文件")
		}
		base, err = c.serviceBaseDir(sup)
		if err != nil {
			return err
		}
		file = p.File
	} else if p.Prev {
		file += ".1"
	}
	target, err := ResolveLogFile(base, file)
	if err != nil {
		return err
	}
	if jar := sup.Spec().JarPath; jar != "" {
		jarAbs, _ := filepath.Abs(jar)
		targetAbs, _ := filepath.Abs(target)
		if pathsEqual(filepath.Clean(jarAbs), filepath.Clean(targetAbs)) {
			return fmt.Errorf("不能清空服务使用的 JAR 文件")
		}
		jarInfo, jarErr := os.Stat(jar)
		logInfo, logErr := os.Stat(target)
		if jarErr == nil && logErr == nil && os.SameFile(jarInfo, logInfo) {
			return fmt.Errorf("不能清空服务使用的 JAR 文件")
		}
	}
	return TruncateLogFile(base, file)
}

func (c *Connector) ClearAgentLog(p proto.LogsPayload) error {
	file, err := agentLogFileName(p)
	if err != nil {
		return err
	}
	return TruncateLogFile(c.paths.LogsDir(), file)
}

func agentLogFileName(p proto.LogsPayload) (string, error) {
	file := p.File
	switch file {
	case "", "agent.log":
		file = "agent.log"
	case "agent-upgrade.log":
	default:
		return "", fmt.Errorf("不支持的 Agent 日志文件")
	}
	if p.Prev {
		file += ".1"
	}
	return file, nil
}

func (c *Connector) ClearNginxLog(p proto.LogsPayload) error {
	if !validFileName(p.File) || !clearableCustomLog(p.File) {
		return fmt.Errorf("非法反向代理日志文件名 %q", p.File)
	}
	dir, err := c.nginxLogDir()
	if err != nil {
		return err
	}
	return TruncateLogFile(dir, p.File)
}
