package agent

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"jarpilot/internal/proto"
)

// NacosInstall extracts an official distribution into an isolated service
// directory and registers its Java process with the ordinary supervisor.
func (c *Connector) NacosInstall(p proto.NacosInstallPayload, downloaders ...fileDownloader) (map[string]any, error) {
	if len(p.Name) > 128 || !nameRe.MatchString(p.Name) || p.Major != 2 && p.Major != 3 {
		return nil, fmt.Errorf("Nacos 服务名或版本无效（仅支持 2.x / 3.x）")
	}
	if p.Format != "zip" && p.Format != "tgz" {
		return nil, fmt.Errorf("Nacos 安装包仅支持 zip / tar.gz")
	}
	if p.Port == 0 {
		p.Port = 8848
	}
	if p.Port < 1 || p.Port > 65535 || p.MemoryMB < 512 || p.MemoryMB > 32768 {
		return nil, fmt.Errorf("Nacos 端口应为 1–65535，内存应为 512–32768 MB")
	}
	if p.JavaHome != "" && !filepath.IsAbs(p.JavaHome) {
		return nil, fmt.Errorf("JDK 目录必须是绝对路径")
	}
	if p.JavaHome != "" {
		if fi, err := os.Stat(jdkJavaPath(p.JavaHome)); err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("所选 JDK 缺少 bin/java，请检查路径")
		}
	}
	if _, err := c.mgr.Get(p.Name); err == nil {
		return nil, fmt.Errorf("服务 %q 已存在", p.Name)
	}
	apps := c.paths.AppsDir()
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return nil, err
	}
	serviceDir := filepath.Join(apps, p.Name)
	if _, err := os.Lstat(serviceDir); err == nil {
		return nil, fmt.Errorf("安装目录 %s 已存在，请选择其它服务名", serviceDir)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	staging, err := os.MkdirTemp(apps, ".nacos-install-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	archive := filepath.Join(staging, "package")
	if err := c.downloadPayload(p.FileID, archive, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}
	root := filepath.Join(staging, "nacos")
	switch p.Format {
	case "zip":
		_, err = extractZip(archive, root, true)
	case "tgz":
		err = extractTarGz(archive, root)
	}
	if err != nil {
		return nil, fmt.Errorf("解压 Nacos 安装包失败: %w", err)
	}
	for _, required := range []string{"target/nacos-server.jar", "conf/application.properties"} {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(required)))
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("安装包缺少普通文件 %s（请上传官方 nacos-server 发行包）", required)
		}
	}
	if _, err := nacosDefaultMode(&ServiceSpec{Kind: "nacos", WorkDir: root, JarPath: filepath.Join(root, "target", "nacos-server.jar")}); err != nil {
		return nil, err
	}
	properties := filepath.Join(root, "conf", "application.properties")
	if err := setNacosMainPort(properties, p.Major, p.Port); err != nil {
		return nil, err
	}
	if p.Major == 3 {
		if err := ensureNacos3Auth(properties); err != nil {
			return nil, err
		}
	}
	if p.AuthConfigured {
		if err := configureNacosAuth(properties, p); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "logs"), 0o755); err != nil {
		return nil, err
	}
	home := c.paths.NacosDir(p.Name)
	spec := nacosServiceSpec(p, home)
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if err := os.Mkdir(serviceDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 Nacos 安装目录失败: %w", err)
	}
	if err := os.Rename(root, home); err != nil {
		_ = os.Remove(serviceDir)
		return nil, fmt.Errorf("安装 Nacos 失败: %w", err)
	}
	if err := c.mgr.Add(spec); err != nil {
		_ = os.RemoveAll(serviceDir)
		return nil, err
	}
	result := map[string]any{"result": "installed", "path": home, "name": p.Name, "started": false}
	if p.Start {
		if err := c.mgr.StartWithDependencies(p.Name); err != nil {
			result["start_error"] = err.Error()
		} else {
			result["started"] = true
		}
	}
	return result, nil
}

func setNacosMainPort(path string, major, port int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	key := "server.port"
	if major == 3 {
		key = "nacos.server.main.port"
	}
	lines := strings.Split(string(data), "\n")
	found := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
			continue
		}
		name, _, ok := strings.Cut(trimmed, "=")
		if ok && strings.TrimSpace(name) == key {
			lines[i] = key + "=" + strconv.Itoa(port)
			found = true
		}
	}
	if !found {
		lines = append(lines, key+"="+strconv.Itoa(port))
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
}

func nacosServiceSpec(p proto.NacosInstallPayload, home string) *ServiceSpec {
	plugins := []string{filepath.Join(home, "plugins"), filepath.Join(home, "plugins", "health"), filepath.Join(home, "plugins", "cmdb"), filepath.Join(home, "plugins", "selector")}
	opts := []string{
		"-Xms" + strconv.Itoa(p.MemoryMB) + "m", "-Xmx" + strconv.Itoa(p.MemoryMB) + "m", "-Xmn" + strconv.Itoa(p.MemoryMB/2) + "m",
		"-Dnacos.home=" + home, "-Dloader.path=" + strings.Join(plugins, ","),
	}
	args := []string{
		"--spring.config.additional-location=file:" + filepath.ToSlash(filepath.Join(home, "conf")) + "/",
		"--logging.config=" + filepath.Join(home, "conf", "nacos-logback.xml"),
	}
	if p.Major == 3 {
		opts = append(opts, "-Dnacos.deployment.type=merged",
			"--add-opens=java.base/java.lang=ALL-UNNAMED",
			"--add-opens=java.base/java.lang.reflect=ALL-UNNAMED",
			"--add-opens=java.base/java.util=ALL-UNNAMED")
		args = append(args, "--server.max-http-request-header-size=524288")
	}
	args = append(args, "nacos.nacos")
	return &ServiceSpec{
		Name: p.Name, Kind: "nacos", NacosMajor: p.Major, Label: fmt.Sprintf("Nacos %d.x", p.Major),
		JarPath: filepath.Join(home, "target", "nacos-server.jar"), JavaHome: p.JavaHome,
		JvmOpts: opts, Args: args, WorkDir: home, AutoStart: p.AutoStart,
		Restart:     RestartPolicy{Enabled: true, MaxRetries: 10, BackoffSeconds: 5},
		HealthCheck: &HealthCheck{Type: "tcp", Target: strconv.Itoa(p.Port), StartupGraceSeconds: 45},
	}
}

// Older JarPilot releases generated standalone=true for every managed Nacos.
// Drop that generated option when loading an existing service definition.
func removeNacosStandalone(spec *ServiceSpec) bool {
	if spec == nil || spec.Kind != "nacos" {
		return false
	}
	filtered := spec.JvmOpts[:0]
	changed := false
	for _, option := range spec.JvmOpts {
		if option == "-Dnacos.standalone=true" {
			changed = true
			continue
		}
		filtered = append(filtered, option)
	}
	if changed {
		spec.JvmOpts = filtered
	}
	return changed
}

// Read the distribution script's literal default MODE without executing a
// backgrounding startup script. The mode is re-read before every Java start.
func nacosDefaultMode(spec *ServiceSpec) (string, error) {
	if spec == nil || spec.Kind != "nacos" {
		return "", fmt.Errorf("不是 Nacos 服务")
	}
	dirs := []string{spec.WorkDir}
	if spec.JarPath != "" {
		dirs = append(dirs, filepath.Dir(filepath.Dir(spec.JarPath)))
	}
	files := []string{"startup.sh", "startup.cmd"}
	if runtime.GOOS == "windows" {
		files[0], files[1] = files[1], files[0]
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		for _, filename := range files {
			path := filepath.Join(dir, "bin", filename)
			data, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return "", fmt.Errorf("读取 Nacos 启动脚本失败: %w", err)
			}
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
				if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(strings.ToLower(line), "rem ") {
					continue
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
					continue
				}
				value = strings.Trim(strings.TrimSpace(value), `"'`)
				if value == "cluster" || value == "standalone" {
					return value, nil
				}
			}
			return "", fmt.Errorf("Nacos 启动脚本 %s 没有可识别的默认 MODE（cluster/standalone）", path)
		}
	}
	return "", fmt.Errorf("Nacos 安装目录缺少 bin/startup.sh 或 startup.cmd，无法读取默认 MODE")
}

func ensureNacos3Auth(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	secret := make([]byte, 32)
	identityKey := make([]byte, 12)
	identityValue := make([]byte, 24)
	for _, buf := range [][]byte{secret, identityKey, identityValue} {
		if _, err := rand.Read(buf); err != nil {
			return err
		}
	}
	values := map[string]string{
		"nacos.core.auth.plugin.nacos.token.secret.key": base64.StdEncoding.EncodeToString(secret),
		"nacos.plugin.auth.nacos.token.secret.key":      base64.StdEncoding.EncodeToString(secret),
		"nacos.core.auth.server.identity.key":           "jarpilot-" + hex.EncodeToString(identityKey),
		"nacos.core.auth.server.identity.value":         hex.EncodeToString(identityValue),
	}
	lines := strings.Split(string(data), "\n")
	seen := map[string]bool{}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if replacement, found := values[key]; found {
			seen[key] = true
			if strings.TrimSpace(value) == "" {
				lines[i] = key + "=" + replacement
			}
		}
	}
	for key, value := range values {
		if !seen[key] {
			lines = append(lines, key+"="+value)
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func configureNacosAuth(path string, p proto.NacosInstallPayload) error {
	if p.TokenSecret != "" {
		secret, err := base64.StdEncoding.DecodeString(p.TokenSecret)
		if err != nil || len(secret) < 32 {
			return fmt.Errorf("Nacos Token 密钥必须是 Base64，解码后至少 32 字节")
		}
	}
	for _, value := range []string{p.IdentityKey, p.IdentityValue} {
		if len(value) > 128 || strings.ContainsAny(value, "\r\n\x00=") {
			return fmt.Errorf("Nacos 服务身份参数无效")
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	current := map[string]string{}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if ok {
			current[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	secret := p.TokenSecret
	if secret == "" {
		secret = current["nacos.core.auth.plugin.nacos.token.secret.key"]
	}
	if secret == "" {
		secret = current["nacos.plugin.auth.nacos.token.secret.key"]
	}
	key, value := p.IdentityKey, p.IdentityValue
	if key == "" {
		key = current["nacos.core.auth.server.identity.key"]
	}
	if value == "" {
		value = current["nacos.core.auth.server.identity.value"]
	}
	if p.AuthEnabled && (secret == "" || key == "" || value == "") {
		if secret == "" {
			raw := make([]byte, 32)
			if _, err := rand.Read(raw); err != nil {
				return err
			}
			secret = base64.StdEncoding.EncodeToString(raw)
		}
		if key == "" {
			raw := make([]byte, 12)
			if _, err := rand.Read(raw); err != nil {
				return err
			}
			key = "jarpilot-" + hex.EncodeToString(raw)
		}
		if value == "" {
			raw := make([]byte, 24)
			if _, err := rand.Read(raw); err != nil {
				return err
			}
			value = hex.EncodeToString(raw)
		}
	}
	values := map[string]string{"nacos.core.auth.system.type": "nacos", "nacos.core.auth.enabled": strconv.FormatBool(p.AuthEnabled)}
	if p.Major == 3 {
		values["nacos.core.auth.admin.enabled"] = strconv.FormatBool(p.AuthEnabled)
		values["nacos.core.auth.console.enabled"] = strconv.FormatBool(p.AuthEnabled)
	}
	if secret != "" {
		values["nacos.core.auth.plugin.nacos.token.secret.key"] = secret
		if p.Major == 3 {
			values["nacos.plugin.auth.nacos.token.secret.key"] = secret
		}
	}
	if key != "" {
		values["nacos.core.auth.server.identity.key"] = key
	}
	if value != "" {
		values["nacos.core.auth.server.identity.value"] = value
	}
	seen := map[string]bool{}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
			continue
		}
		name, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if replacement, found := values[name]; found {
			lines[i] = name + "=" + replacement
			seen[name] = true
		}
	}
	for name, value := range values {
		if !seen[name] {
			lines = append(lines, name+"="+value)
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
