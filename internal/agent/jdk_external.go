package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

func (c *Connector) externalJDKFile() string {
	return filepath.Join(c.paths.Base, "external-jdks.yaml")
}

func (c *Connector) loadExternalJDKs() ([]proto.JdkRegisterPayload, error) {
	data, err := securefile.ReadFile(c.externalJDKFile())
	if os.IsNotExist(err) {
		return []proto.JdkRegisterPayload{}, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []proto.JdkRegisterPayload
	if err := yaml.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("机器 JDK 登记文件无效: %w", err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !validFileName(entry.Name) || !filepath.IsAbs(entry.Path) || seen[entry.Name] {
			return nil, fmt.Errorf("机器 JDK 登记文件包含非法或重复条目")
		}
		seen[entry.Name] = true
	}
	return entries, nil
}

func (c *Connector) saveExternalJDKs(entries []proto.JdkRegisterPayload) error {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	data, err := yaml.Marshal(entries)
	if err != nil {
		return err
	}
	return writeDBConfigAtomic(c.externalJDKFile(), data)
}

func (c *Connector) externalJDKPath(name string) (string, error) {
	entries, err := c.loadExternalJDKs()
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.Name == name {
			return entry.Path, nil
		}
	}
	return "", nil
}

func (c *Connector) JdkRegister(p proto.JdkRegisterPayload) (map[string]any, error) {
	c.jdkMu.Lock()
	defer c.jdkMu.Unlock()
	if !validFileName(p.Name) || !filepath.IsAbs(p.Path) {
		return nil, fmt.Errorf("请填写有效名称和 JDK 绝对目录")
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(p.Path))
	if err != nil {
		return nil, fmt.Errorf("JDK 目录不存在: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("JDK 路径不是目录")
	}
	java, err := os.Stat(jdkJavaPath(resolved))
	if err != nil || !java.Mode().IsRegular() {
		return nil, fmt.Errorf("JDK 目录缺少 bin/java%s", exeSuffix())
	}
	if _, err := os.Lstat(filepath.Join(c.paths.JDKDir(), p.Name)); err == nil {
		return nil, fmt.Errorf("名称已被 JarPilot 安装的 JDK 使用")
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	entries, err := c.loadExternalJDKs()
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Name == p.Name || pathsEqual(entry.Path, resolved) {
			return nil, fmt.Errorf("JDK 名称或路径已登记")
		}
	}
	entries = append(entries, proto.JdkRegisterPayload{Name: p.Name, Path: resolved})
	if err := c.saveExternalJDKs(entries); err != nil {
		return nil, err
	}
	return map[string]any{"result": "ok", "path": resolved}, nil
}

func (c *Connector) JdkUnregister(name string) (map[string]any, error) {
	c.jdkMu.Lock()
	defer c.jdkMu.Unlock()
	if !validFileName(name) {
		return nil, fmt.Errorf("JDK 名称无效")
	}
	entries, err := c.loadExternalJDKs()
	if err != nil {
		return nil, err
	}
	next := make([]proto.JdkRegisterPayload, 0, len(entries))
	found := false
	for _, entry := range entries {
		if entry.Name == name {
			found = true
			continue
		}
		next = append(next, entry)
	}
	if !found {
		return nil, fmt.Errorf("机器已有 JDK 登记不存在")
	}
	if err := c.saveExternalJDKs(next); err != nil {
		return nil, err
	}
	return map[string]any{"result": "ok"}, nil
}
