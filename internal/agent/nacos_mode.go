package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"jarpilot/internal/proto"
)

var (
	// host, host:port, with the optional parameters cluster.conf supports.
	nacosMemberRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]{1,5})?(\?[A-Za-z0-9_.=&-]+)?$`)
)

// nacosModeValue returns the literal default MODE assigned by a line of
// startup.sh / startup.cmd.
func nacosModeValue(line string) (string, bool) {
	line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(strings.ToLower(line), "rem ") {
		return "", false
	}
	if strings.HasPrefix(line, "export ") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
	}
	if strings.HasPrefix(strings.ToLower(line), "set ") {
		line = strings.TrimSpace(line[4:])
	}
	line = strings.Trim(line, `"`)
	key, value, ok := strings.Cut(line, "=")
	if !ok || !strings.EqualFold(strings.TrimSpace(key), "MODE") {
		return "", false
	}
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	return value, value == "cluster" || value == "standalone"
}

// setNacosDefaultMode rewrites the default MODE of the startup scripts, which
// every later start of the service reads.
func setNacosDefaultMode(home, mode string) error {
	found := false
	for _, name := range []string{"startup.sh", "startup.cmd"} {
		path := filepath.Join(home, "bin", name)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			value, ok := nacosModeValue(line)
			if !ok {
				continue
			}
			at := strings.Index(line, "=")
			lines[i] = line[:at] + strings.Replace(line[at:], value, mode, 1)
			found = true
			break
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o755); err != nil {
			return fmt.Errorf("写入 Nacos 启动脚本失败: %w", err)
		}
	}
	if !found {
		return fmt.Errorf("Nacos 启动脚本没有可识别的默认 MODE，无法设置运行模式")
	}
	return nil
}

func validateNacosMode(p proto.NacosInstallPayload) error {
	switch p.Mode {
	case "", "standalone", "cluster":
	default:
		return fmt.Errorf("Nacos 运行模式无效")
	}
	if p.Mode == "" && (p.DB != nil || len(p.Members) > 0) {
		return fmt.Errorf("设置数据库或集群成员时必须选择运行模式")
	}
	if p.DB != nil {
		if p.DB.Type == "" || p.DB.KeepPassword {
			return fmt.Errorf("数据库配置无效")
		}
		if err := validateNacosDatabase(*p.DB); err != nil {
			return err
		}
	}
	if len(p.Members) > 0 && p.Mode != "cluster" {
		return fmt.Errorf("只有集群模式可以设置集群成员")
	}
	if len(p.Members) > 32 {
		return fmt.Errorf("集群成员最多 32 个")
	}
	for _, member := range p.Members {
		if !nacosMemberRe.MatchString(member) {
			return fmt.Errorf("集群成员 %q 无效，应为 IP:端口", member)
		}
	}
	return nil
}

// configureNacosMode applies the chosen mode, datasource and members to an
// unpacked distribution.
func configureNacosMode(home string, p proto.NacosInstallPayload) error {
	if p.Mode == "" {
		return nil
	}
	if err := setNacosDefaultMode(home, p.Mode); err != nil {
		return err
	}
	properties := filepath.Join(home, "conf", "application.properties")
	if p.DB != nil {
		if p.DB.Type == "dm" {
			if err := ensureNacosDMPlugin(home); err != nil && p.Start {
				return err
			}
		}
		if p.Start {
			if missing := nacosMissingJars(home, p.DB.Type); len(missing) > 0 {
				return fmt.Errorf("安装包缺少连接 %s 所需的%s；请“只部署”，把 JAR 放入 plugins 目录后再启动", dbTypeLabel(p.DB.Type), strings.Join(missing, "、"))
			}
		}
		if _, err := writeNacosDatabase(properties, *p.DB, p.Major); err != nil {
			return err
		}
		if err := os.Chmod(properties, 0o600); err != nil { // it now holds a password
			return err
		}
	}
	clusterConf := filepath.Join(home, "conf", "cluster.conf")
	if len(p.Members) > 0 {
		if err := os.WriteFile(clusterConf, []byte(strings.Join(p.Members, "\n")+"\n"), 0o644); err != nil {
			return err
		}
	}
	if p.Mode == "cluster" && p.Start {
		data, err := os.ReadFile(properties)
		if err != nil {
			return err
		}
		if num := nacosProperties(string(data))["db.num"]; num == "" || num == "0" {
			return fmt.Errorf("集群模式必须使用外部数据库，请填写数据库连接；也可以先“只部署”，在 conf/application.properties 配好数据库后再启动")
		}
		if _, err := os.Stat(clusterConf); os.IsNotExist(err) {
			return fmt.Errorf("集群模式需要 conf/cluster.conf，请填写集群成员")
		}
	}
	return nil
}

func escapeProperty(value string) string {
	var out strings.Builder
	for _, r := range value {
		switch {
		case r == '\\':
			out.WriteString(`\\`)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(&out, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		case r > 126:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}
