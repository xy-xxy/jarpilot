package agent

import (
	"fmt"
	"jarpilot/internal/logfile"
	"os"
	"path/filepath"
	"strings"

	"jarpilot/internal/proto"
)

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
	if sup.isContainer() && p.File == "" && !p.Prev {
		return fmt.Errorf("容器日志由 Docker 保存并自动轮转，不能在这里清空")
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
	} else if p.Prev && !sup.isContainer() {
		file += ".1"
	}
	target, err := logfile.Resolve(base, file)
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
	return logfile.Truncate(base, file)
}

func (c *Connector) ClearAgentLog(p proto.LogsPayload) error {
	file, err := agentLogFileName(p)
	if err != nil {
		return err
	}
	return logfile.Truncate(c.paths.LogsDir(), file)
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
	return logfile.Truncate(dir, p.File)
}
