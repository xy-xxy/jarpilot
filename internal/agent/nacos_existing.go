package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// nacosExistingMetadata only reads non-secret deployment metadata from the
// distribution beside the running JAR. Unknown versions remain explicit so
// the operator can select the correct generation before takeover.
func nacosExistingMetadata(jar string) (home string, major, port int) {
	home = filepath.Dir(filepath.Dir(jar))
	port = 8848
	data, err := os.ReadFile(filepath.Join(home, "conf", "application.properties"))
	if err != nil {
		return home, 0, port
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	if values["nacos.server.main.port"] != "" || values["nacos.console.port"] != "" || values["nacos.core.auth.admin.enabled"] != "" {
		major = 3
	} else if values["server.port"] != "" {
		major = 2
	}
	key := "server.port"
	if major == 3 {
		key = "nacos.server.main.port"
	}
	if value := values[key]; value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed >= 1 && parsed <= 65535 {
			port = parsed
		}
	}
	return home, major, port
}

func validateExistingNacos(spec *ServiceSpec) error {
	if spec.NacosMajor != 2 && spec.NacosMajor != 3 {
		return fmt.Errorf("接管 Nacos 前请选择 2.x 或 3.x 版本")
	}
	if spec.HealthCheck == nil || spec.HealthCheck.Type != "tcp" {
		return fmt.Errorf("接管 Nacos 前请填写主服务端口用于健康检查")
	}
	port, err := strconv.Atoi(spec.HealthCheck.Target)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("Nacos 主服务端口必须是 1–65535")
	}
	if _, err := nacosDefaultMode(spec); err != nil {
		return fmt.Errorf("接管后无法按官方脚本恢复启动模式: %w", err)
	}
	return nil
}
