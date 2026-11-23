package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func isTomcatCommand(args []string) bool {
	for _, arg := range args {
		if strings.EqualFold(filepath.Base(arg), "org.apache.catalina.startup.Bootstrap") || strings.Contains(strings.ToLower(arg), "org.apache.catalina.startup.bootstrap") {
			return true
		}
	}
	return false
}

type ExistingServicePayload struct {
	Spec          ServiceSpec `json:"spec"`
	PID           int         `json:"pid,omitempty"`
	Identity      string      `json:"identity,omitempty"`
	RedisNoConfig bool        `json:"redis_no_config,omitempty"`
}

// InspectExisting reads metadata only; registering or signalling requires a
// separate authenticated request and another process-identity check.
func InspectExisting(pid int) (map[string]any, error) {
	if details, err := inspectProcess(pid); err == nil && isTomcatCommand(details.Args) {
		identity, err := processIdentity(pid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"pid": pid, "identity": identity, "kind": "tomcat", "executable": details.Executable, "workdir": details.WorkingDir,
			"exec": details.Args, "args": details.Args[1:], "jvm_opts": []string{}, "jar": ""}, nil
	}
	if details, kind, err := inspectManagedBinaryProcess(pid); err == nil {
		args := []string{}
		argsRecovered := true
		if len(details.Args) > 1 {
			args = details.Args[1:]
		}
		if kind == "redis" && redisProcessTitleReplaced(details.Args) {
			args, argsRecovered = []string{}, false
		}
		if kind == "redis" && len(args) > 0 && !strings.HasPrefix(args[0], "--") && !filepath.IsAbs(args[0]) && details.WorkingDir != "" {
			args[0] = filepath.Join(details.WorkingDir, args[0])
		}
		return map[string]any{"pid": details.PID, "identity": details.Identity, "kind": kind,
			"executable": details.Executable, "workdir": details.WorkingDir,
			"exec": append([]string{details.Executable}, args...), "args": args, "args_recovered": argsRecovered, "jvm_opts": []string{}, "jar": ""}, nil
	}
	p, err := inspectJavaProcess(pid)
	if err != nil {
		return nil, err
	}
	index, err := javaJarIndex(p.Args)
	if err != nil {
		return nil, err
	}
	jar, err := existingJarPath(p)
	if err != nil {
		return nil, err
	}
	kind := managedProcessKind(p.Executable, jar)
	result := map[string]any{"pid": p.PID, "identity": p.Identity, "kind": kind, "jar": jar, "workdir": p.WorkingDir,
		"java_home": filepath.Dir(filepath.Dir(p.Executable)), "jvm_opts": p.Args[1:index], "args": p.Args[index+2:]}
	if kind == "nacos" {
		home, major, port := nacosExistingMetadata(jar)
		result["nacos_home"], result["nacos_major"], result["nacos_port"] = home, major, port
	}
	return result, nil
}

func inspectManagedBinaryProcess(pid int) (ProcessDetails, string, error) {
	identity, err := processIdentity(pid)
	if err != nil {
		return ProcessDetails{}, "", err
	}
	proc, err := inspectProcess(pid)
	if err != nil {
		return ProcessDetails{}, "", err
	}
	kind := managedProcessKind(proc.Executable, "")
	if kind != "redis" && kind != "minio" && kind != "rustfs" {
		return ProcessDetails{}, "", fmt.Errorf("PID %d 不是受支持的缓存/文件服务进程", pid)
	}
	if !filepath.IsAbs(proc.Executable) {
		return ProcessDetails{}, "", fmt.Errorf("无法读取进程的真实可执行文件路径")
	}
	after, err := processIdentity(pid)
	if err != nil || after != identity {
		return ProcessDetails{}, "", fmt.Errorf("检查期间 PID %d 已变化", pid)
	}
	proc.PID, proc.Identity = pid, identity
	return proc, kind, nil
}

func existingJarPath(p ProcessDetails) (string, error) {
	jar, err := javaJarArgument(p.Args)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(jar) {
		if p.WorkingDir == "" {
			return "", fmt.Errorf("无法核实该进程的相对 JAR 路径，请改用绝对 JAR 路径启动后再接管")
		}
		jar = filepath.Join(p.WorkingDir, jar)
	}
	return filepath.Clean(jar), nil
}

func (m *Manager) RegisterExisting(p ExistingServicePayload) error {
	if p.PID < 0 {
		return fmt.Errorf("PID 无效")
	}
	binary := p.Spec.Kind == "redis" || p.Spec.Kind == "minio" || p.Spec.Kind == "rustfs" || p.Spec.Kind == "tomcat"
	if binary {
		if p.PID <= 0 || p.Spec.JarPath != "" || len(p.Spec.Exec) == 0 || !filepath.IsAbs(p.Spec.Exec[0]) {
			return fmt.Errorf("接管现有进程需填写运行 PID 和绝对可执行文件路径")
		}
		if p.Spec.Kind == "redis" {
			if len(p.Spec.Exec) == 1 && !p.RedisNoConfig {
				return fmt.Errorf("无法从 PID 确认 Redis 原启动配置；请填写原 redis.conf 的绝对路径，或明确确认无配置文件")
			}
			if err := validateExistingRedisArgs(p.Spec.Exec); err != nil {
				return err
			}
		}
		if (p.Spec.Kind == "minio" && (p.Spec.Env["MINIO_ROOT_USER"] == "" || p.Spec.Env["MINIO_ROOT_PASSWORD"] == "")) ||
			(p.Spec.Kind == "rustfs" && (p.Spec.Env["RUSTFS_ACCESS_KEY"] == "" || p.Spec.Env["RUSTFS_SECRET_KEY"] == "")) {
			return fmt.Errorf("接管文件服务前请填写原管理员账号与密码的环境变量，避免下次重启使用默认凭据")
		}
	} else if len(p.Spec.Exec) != 0 || p.Spec.JarPath == "" {
		return fmt.Errorf("已有 JAR 服务必须使用 JAR 路径，不能指定 exec 命令")
	}
	if p.Spec.Kind == "nacos" {
		if err := validateExistingNacos(&p.Spec); err != nil {
			return err
		}
	}
	if err := p.Spec.Validate(); err != nil {
		return err
	}
	target := p.Spec.JarPath
	if binary {
		target = p.Spec.Exec[0]
	}
	fi, err := os.Stat(target)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("目标机器上的程序文件不存在或不是普通文件")
	}
	if p.Spec.WorkDir != "" {
		work, err := os.Stat(p.Spec.WorkDir)
		if !filepath.IsAbs(p.Spec.WorkDir) || err != nil || !work.IsDir() {
			return fmt.Errorf("工作目录必须是目标机器上存在的绝对目录")
		}
	}
	if p.PID > 0 {
		if p.Identity == "" {
			return fmt.Errorf("请先读取并确认运行进程信息")
		}
		var proc ProcessDetails
		var kind string
		if binary {
			if p.Spec.Kind == "tomcat" {
				proc, err = inspectProcess(p.PID)
				if err == nil && !isTomcatCommand(proc.Args) {
					err = fmt.Errorf("PID 不是 Tomcat Bootstrap 进程")
				}
				kind = "tomcat"
			} else {
				proc, kind, err = inspectManagedBinaryProcess(p.PID)
			}
		} else {
			proc, err = inspectJavaProcess(p.PID)
		}
		if err != nil {
			return err
		}
		if binary && kind != p.Spec.Kind {
			if p.Spec.Kind == "tomcat" && isTomcatCommand(proc.Args) {
				kind = "tomcat"
			}
		}
		if binary && kind != p.Spec.Kind {
			return fmt.Errorf("PID 进程类型与选择的服务类型不一致")
		}
		if binary && kind == "redis" && p.RedisNoConfig && len(p.Spec.Exec) == 1 && !redisProcessTitleReplaced(proc.Args) && len(proc.Args) > 1 {
			return fmt.Errorf("原 Redis 进程有启动参数，不能确认它未使用配置文件或额外参数")
		}
		if proc.Identity != p.Identity {
			return fmt.Errorf("进程已变化，请重新读取进程信息")
		}
		actual := proc.Executable
		if !binary {
			actual, err = existingJarPath(proc)
			if err != nil {
				return err
			}
			if p.Spec.Kind == "nacos" && !isNacosJar(actual) {
				return fmt.Errorf("PID 运行的不是 Nacos JAR")
			}
		}
		actualInfo, err := os.Stat(actual)
		if err != nil || !os.SameFile(fi, actualInfo) {
			return fmt.Errorf("PID 运行的 JAR 与填写路径不一致，拒绝接管")
		}
		if proc.WorkingDir == "" && p.Spec.WorkDir == "" {
			return fmt.Errorf("无法读取原进程工作目录，请填写原工作目录后再接管")
		}
	}
	return m.AddExisting(&p.Spec, p.PID, p.Identity)
}

func validateExistingRedisArgs(command []string) error {
	if len(command) < 2 || strings.HasPrefix(command[1], "--") {
		return nil // Redis can be started entirely with command-line options.
	}
	if !filepath.IsAbs(command[1]) {
		return fmt.Errorf("Redis 配置文件参数必须是绝对路径；无配置文件时请使用命令行选项")
	}
	config, err := os.Stat(command[1])
	if err != nil || !config.Mode().IsRegular() {
		return fmt.Errorf("Redis 配置文件 %q 不存在或不是普通文件，请填写目标机器上的原 redis.conf 绝对路径", command[1])
	}
	return nil
}

func redisProcessTitleReplaced(args []string) bool {
	if len(args) == 0 {
		return true
	}
	name := strings.ToLower(filepath.Base(args[0]))
	if strings.HasPrefix(name, "redis-server ") {
		return true
	}
	return len(args) > 1 && args[1] == ""
}
