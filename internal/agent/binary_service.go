package agent

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"jarpilot/internal/proto"
)

const maxLicenseSize = 32 << 10

// BinaryServiceInstall registers a foreground Redis, CDM, MinIO or RustFS
// process. The upload is either the program itself or a package containing it.
// The executable and configuration are separate from persistent data so an
// ordinary service-file operation cannot accidentally erase object data.
func (c *Connector) BinaryServiceInstall(p proto.BinaryServiceInstallPayload, downloaders ...fileDownloader) (map[string]any, error) {
	if len(p.Name) > 128 || !nameRe.MatchString(p.Name) {
		return nil, fmt.Errorf("无效的服务名")
	}
	cache := p.Kind == "redis" || p.Kind == "cdm"
	if !cache && p.Kind != "minio" && p.Kind != "rustfs" {
		return nil, fmt.Errorf("未知服务类型 %q", p.Kind)
	}
	if p.Kind == "cdm" && installOS != "linux" {
		return nil, fmt.Errorf("达梦新云缓存数据库（CDM）只支持 Linux")
	}
	if len(p.License) > 0 && p.Kind != "cdm" || len(p.License) > maxLicenseSize {
		return nil, fmt.Errorf("授权文件仅用于 CDM，且不能超过 32 KB")
	}
	if ip := net.ParseIP(p.Bind); ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("监听地址必须是 IPv4 地址")
	}
	if p.Port < 1 || p.Port > 65535 {
		return nil, fmt.Errorf("服务端口必须是 1–65535")
	}
	if !cache && (p.ConsolePort < 1 || p.ConsolePort > 65535 || p.ConsolePort == p.Port) {
		return nil, fmt.Errorf("控制台端口必须与 API 端口不同，且为 1–65535")
	}
	if p.Size <= 0 || p.Size > 1<<30 {
		return nil, fmt.Errorf("上传文件大小必须为 1 字节至 1 GB")
	}
	if p.DataDir != "" && (!filepath.IsAbs(p.DataDir) || filepath.Dir(filepath.Clean(p.DataDir)) == filepath.Clean(p.DataDir)) {
		return nil, fmt.Errorf("数据目录必须是非根目录的绝对路径")
	}
	if _, err := c.mgr.Get(p.Name); err == nil {
		return nil, fmt.Errorf("服务 %q 已存在", p.Name)
	}
	appDir := filepath.Join(c.paths.AppsDir(), p.Name)
	if _, err := os.Lstat(appDir); err == nil {
		return nil, fmt.Errorf("程序目录 %s 已存在，请换一个服务名", appDir)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	username, password, err := binaryServiceCredentials(p)
	if err != nil {
		return nil, err
	}
	dataDir := p.DataDir
	if dataDir == "" {
		root := "storage"
		if cache {
			root = "cache"
		}
		dataDir = filepath.Join(c.paths.Base, root, p.Name)
	}
	if p.Kind == "cdm" {
		// CDM's handling of quoted values is undocumented, so paths are written bare.
		for _, path := range []string{appDir, dataDir} {
			if strings.ContainsAny(path, " \t\r\n\"'#") {
				return nil, fmt.Errorf("CDM 的程序和数据目录不能包含空格、引号或 #: %s", path)
			}
		}
	}
	if err := os.MkdirAll(c.paths.AppsDir(), 0o755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(c.paths.AppsDir(), ".binary-install-")
	if err != nil {
		return nil, err
	}
	defer retryWindows(func() error { return os.RemoveAll(staging) })
	upload, stagedApp := filepath.Join(staging, "upload"), filepath.Join(staging, "app")
	if err := c.downloadPayload(p.FileID, upload, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}
	if err := os.Mkdir(stagedApp, 0o755); err != nil {
		return nil, err
	}
	program := filepath.Join(stagedApp, "bin", p.Kind+exeSuffix())
	switch p.Kind {
	case "cdm":
		home := filepath.Join(stagedApp, "cdm")
		program = filepath.Join(home, "bin", cdmProgram)
		if err := stageCDM(upload, staging, home, p.License); err != nil {
			return nil, err
		}
		sample, err := cdmSample(home)
		if err != nil {
			return nil, err
		}
		config := cdmConfig(sample, filepath.Join(appDir, "cdm"), p.Bind, p.Port, dataDir, password)
		if err := os.WriteFile(filepath.Join(stagedApp, "cdm_server.ini"), config, 0o600); err != nil {
			return nil, err
		}
	default:
		if err := stageProgram(p.Kind, upload, staging, program); err != nil {
			return nil, err
		}
	}
	if err := c.trialRun(p.Kind, program, staging); err != nil {
		return nil, err
	}
	if p.Kind == "redis" {
		config := fmt.Sprintf("bind %s\nport %d\ndaemonize no\ndir %s\nappendonly yes\nrequirepass %s\n", p.Bind, p.Port, strconv.Quote(dataDir), password)
		if err := os.WriteFile(filepath.Join(stagedApp, "redis.conf"), []byte(config), 0o600); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	spec := binaryServiceSpec(p, appDir, dataDir, username, password)
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if err := retryWindows(func() error { return os.Rename(stagedApp, appDir) }); err != nil {
		return nil, fmt.Errorf("安装程序目录失败: %w", err)
	}
	if err := c.mgr.Add(spec); err != nil {
		_ = os.RemoveAll(appDir)
		return nil, err
	}
	result := map[string]any{"result": "installed", "name": p.Name, "kind": p.Kind, "path": appDir, "data_dir": dataDir, "started": false, "password": password}
	if username != "" {
		result["username"] = username
	}
	if p.Start {
		if err := c.mgr.StartWithDependencies(p.Name); err != nil {
			result["start_error"] = err.Error()
		} else {
			result["started"] = true
		}
	}
	return result, nil
}

func binaryServiceSpec(p proto.BinaryServiceInstallPayload, appDir, dataDir, username, password string) *ServiceSpec {
	bin := filepath.Join(appDir, "bin", p.Kind+exeSuffix())
	addr := net.JoinHostPort(p.Bind, strconv.Itoa(p.Port))
	healthTarget := addr
	if p.Bind == "0.0.0.0" {
		healthTarget = net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port))
	}
	// CDM speaks the Redis protocol and is stored as a "redis" service: older
	// Agents skip services of an unknown kind, so a downgrade would lose it.
	kind := p.Kind
	if kind == "cdm" {
		kind = "redis"
	}
	spec := &ServiceSpec{
		Name: p.Name, Kind: kind, Label: map[string]string{"redis": "Redis", "cdm": "达梦新云 CDM", "minio": "MinIO", "rustfs": "RustFS"}[p.Kind],
		WorkDir: appDir, AutoStart: p.AutoStart,
		Restart:     RestartPolicy{Enabled: true, MaxRetries: 10, BackoffSeconds: 5},
		HealthCheck: &HealthCheck{Type: "tcp", Target: healthTarget, StartupGraceSeconds: 20},
	}
	switch p.Kind {
	case "redis":
		spec.Exec = []string{bin, filepath.Join(appDir, "redis.conf")}
	case "cdm":
		spec.Exec = []string{filepath.Join(appDir, "cdm", "bin", cdmProgram), filepath.Join(appDir, "cdm_server.ini")}
	case "minio":
		spec.Exec = []string{bin, "server", "--address", addr, "--console-address", net.JoinHostPort(p.Bind, strconv.Itoa(p.ConsolePort)), dataDir}
		spec.Env = map[string]string{"MINIO_ROOT_USER": username, "MINIO_ROOT_PASSWORD": password}
	case "rustfs":
		// --console-enable is a flag without a value: a "true" after it is
		// taken as a second data directory (see removeRustFSConsoleValue).
		spec.Exec = []string{bin, "server", "--address", addr, "--console-enable", "--console-address", net.JoinHostPort(p.Bind, strconv.Itoa(p.ConsolePort)), dataDir}
		spec.Env = map[string]string{"RUSTFS_ACCESS_KEY": username, "RUSTFS_SECRET_KEY": password}
	}
	return spec
}

func binaryServiceCredentials(p proto.BinaryServiceInstallPayload) (string, string, error) {
	username := p.Username
	password := p.Password
	cache := p.Kind == "redis" || p.Kind == "cdm"
	if !cache && username == "" {
		raw := make([]byte, 10)
		if _, err := rand.Read(raw); err != nil {
			return "", "", err
		}
		username = "JP" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	}
	if password == "" {
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			return "", "", err
		}
		password = hex.EncodeToString(raw)
		if p.Kind == "cdm" {
			// Mixed character classes, in case the server enforces complexity.
			password = "Jp_" + hex.EncodeToString(raw[:16])
		}
	}
	if cache {
		if strings.IndexFunc(password, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
		}) >= 0 || len(password) < 8 {
			return "", "", fmt.Errorf("密码至少 8 位且只允许字母、数字、点、横线和下划线")
		}
	} else {
		if len(username) < 3 || len(username) > 64 || strings.IndexFunc(username, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
		}) >= 0 {
			return "", "", fmt.Errorf("管理员账号须为 3–64 位字母、数字、横线或下划线")
		}
		if len(password) < 12 || len(password) > 128 || strings.ContainsAny(password, "\r\n\x00") {
			return "", "", fmt.Errorf("管理员密码须为 12–128 位且不能含换行")
		}
	}
	return username, password, nil
}

// removeRustFSConsoleValue repairs RustFS services deployed by releases up to
// 0.67.1, which started RustFS with "--console-enable true". RustFS takes
// --console-enable as a flag without a value, so "true" became a second data
// directory beside the program (WorkDir/true); RustFS 1.0 and later refuse
// two data directories on one disk and do not start. The "true" is dropped
// when that directory holds nothing. When an older RustFS has stored data
// there, it is kept and the directory returned: dropping it would leave
// RustFS without half of its disks.
func removeRustFSConsoleValue(spec *ServiceSpec) (changed bool, inUse string) {
	if spec == nil || spec.Kind != "rustfs" || spec.WorkDir == "" {
		return false, ""
	}
	for i := 0; i+1 < len(spec.Exec); i++ {
		if spec.Exec[i] != "--console-enable" || !strings.EqualFold(spec.Exec[i+1], "true") {
			continue
		}
		dir := filepath.Join(spec.WorkDir, spec.Exec[i+1])
		if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 || err != nil && !os.IsNotExist(err) {
			return false, dir
		}
		spec.Exec = append(spec.Exec[:i+1:i+1], spec.Exec[i+2:]...)
		return true, ""
	}
	return false, ""
}
