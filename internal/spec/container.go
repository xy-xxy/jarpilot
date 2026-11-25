package spec

import (
	"fmt"
	"net"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// KindContainer services run as a container of the machine's Docker or Podman.
const KindContainer = "container"

// Container is how such a service is run. Environment variables are kept in
// ServiceSpec.Env; relative mount sources and file management use WorkDir.
type Container struct {
	// Runtime is docker or podman; the Agent fills it in when deploying.
	Runtime string `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	// Image is the reference as given; ImageID pins the exact image, because a
	// tag may be moved to another one later.
	Image   string `yaml:"image" json:"image"`
	ImageID string `yaml:"image_id,omitempty" json:"image_id,omitempty"`
	// Ports and Mounts use the notation of "docker run -p" and "-v".
	Ports      []string `yaml:"ports,omitempty" json:"ports,omitempty"`
	Mounts     []string `yaml:"mounts,omitempty" json:"mounts,omitempty"`
	Network    string   `yaml:"network,omitempty" json:"network,omitempty"`
	Entrypoint string   `yaml:"entrypoint,omitempty" json:"entrypoint,omitempty"`
	Command    []string `yaml:"command,omitempty" json:"command,omitempty"`
	Memory     string   `yaml:"memory,omitempty" json:"memory,omitempty"`
	CPUs       string   `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	// Options are further "docker create" options, one "--name=value" each.
	Options []string `yaml:"options,omitempty" json:"options,omitempty"`
	// StopSeconds is how long the program may take to end; 0 uses the default.
	StopSeconds int `yaml:"stop_seconds,omitempty" json:"stop_seconds,omitempty"`
	// History lists the images that ran before, newest first.
	History []ContainerImage `yaml:"history,omitempty" json:"history,omitempty"`
}

type ContainerImage struct {
	Image   string `yaml:"image" json:"image"`
	ImageID string `yaml:"image_id" json:"image_id"`
	At      string `yaml:"at,omitempty" json:"at,omitempty"`
}

const (
	ContainerHistoryMax  = 5
	containerListMax     = 64
	containerValueMax    = 4096
	DefaultContainerStop = 15
	maxContainerStop     = 600
)

var (
	imageRefRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)
	imageIDRe       = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	portRe          = regexp.MustCompile(`^(?:(\[[0-9A-Fa-f:.]+\]|[0-9.]+):)?(\d{1,5})(?:-(\d{1,5}))?:(\d{1,5})(?:-(\d{1,5}))?(?:/(tcp|udp|sctp))?$`)
	mountRe         = regexp.MustCompile(`^([A-Za-z]:[\\/][^:]*|[^:]+):([^:]+)(?::([A-Za-z,]+))?$`)
	volumeNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{1,254}$`)
	networkRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,254}$`)
	memoryRe        = regexp.MustCompile(`^\d+(\.\d+)?[bkmgBKMG]?$`)
	cpusRe          = regexp.MustCompile(`^\d+(\.\d+)?$`)
	envNameRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	optionRe        = regexp.MustCompile(`^--([a-z][a-z0-9-]*)(?:=((?s).*))?$`)
	windowsDriveRe  = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	mountModeValues = map[string]bool{"ro": true, "rw": true, "z": true, "Z": true, "U": true, "nocopy": true, "cached": true, "delegated": true, "consistent": true,
		"shared": true, "rshared": true, "slave": true, "rslave": true, "private": true, "rprivate": true}
)

// ValidImageRef reports whether ref can be passed to the runtime as an image.
func ValidImageRef(ref string) bool { return imageRefRe.MatchString(ref) }

func ValidImageID(id string) bool { return imageIDRe.MatchString(id) }

type PortMapping struct {
	HostIP                                       string
	HostFrom, HostTo, ContainerFrom, ContainerTo int
	Protocol                                     string
}

func ParsePort(value string) (PortMapping, error) {
	bad := fmt.Errorf("端口映射 %q 无效，应为 宿主机端口:容器端口，例如 8080:80、127.0.0.1:8080:80、53:53/udp", value)
	match := portRe.FindStringSubmatch(value)
	if match == nil {
		return PortMapping{}, bad
	}
	mapping := PortMapping{HostIP: strings.Trim(match[1], "[]"), Protocol: match[6]}
	if mapping.Protocol == "" {
		mapping.Protocol = "tcp"
	}
	if mapping.HostIP != "" && net.ParseIP(mapping.HostIP) == nil {
		return PortMapping{}, bad
	}
	number := func(text, fallback string) int {
		if text == "" {
			text = fallback
		}
		n, _ := strconv.Atoi(text)
		return n
	}
	mapping.HostFrom, mapping.HostTo = number(match[2], ""), number(match[3], match[2])
	mapping.ContainerFrom, mapping.ContainerTo = number(match[4], ""), number(match[5], match[4])
	for _, port := range []int{mapping.HostFrom, mapping.HostTo, mapping.ContainerFrom, mapping.ContainerTo} {
		if port < 1 || port > 65535 {
			return PortMapping{}, bad
		}
	}
	if mapping.HostTo < mapping.HostFrom || mapping.HostTo-mapping.HostFrom != mapping.ContainerTo-mapping.ContainerFrom || mapping.HostTo-mapping.HostFrom > 1000 {
		return PortMapping{}, bad
	}
	return mapping, nil
}

type MountMapping struct {
	// Source is an absolute host path, a path below the service directory
	// (beginning with "./") or, if Volume is set, the name of a volume.
	Source, Target, Mode string
	Volume               bool
}

func ParseMount(value string) (MountMapping, error) {
	bad := fmt.Errorf("目录挂载 %q 无效，应为 宿主机路径或卷名:容器内路径，可加 :ro，例如 /data/app:/data、./conf:/etc/app:ro、app-data:/var/lib/app", value)
	match := mountRe.FindStringSubmatch(value)
	if match == nil || strings.ContainsAny(value, "\r\n\x00") {
		return MountMapping{}, bad
	}
	mount := MountMapping{Source: match[1], Target: match[2], Mode: match[3]}
	if !strings.HasPrefix(mount.Target, "/") || path.Clean(mount.Target) == "/" {
		return MountMapping{}, bad
	}
	if mount.Mode != "" {
		for _, mode := range strings.Split(mount.Mode, ",") {
			if !mountModeValues[mode] {
				return MountMapping{}, fmt.Errorf("目录挂载 %q 的选项 %q 无效，常用 ro（只读）", value, mode)
			}
		}
	}
	for _, part := range strings.FieldsFunc(mount.Source, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return MountMapping{}, fmt.Errorf("目录挂载 %q 的路径不能包含 ..", value)
		}
	}
	switch {
	case strings.HasPrefix(mount.Source, "/"), windowsDriveRe.MatchString(mount.Source):
	case strings.HasPrefix(mount.Source, "./") && len(mount.Source) > 2:
	case volumeNameRe.MatchString(mount.Source):
		mount.Volume = true
	default:
		return MountMapping{}, bad
	}
	return mount, nil
}

// Options that JarPilot sets itself, and where to enter them instead.
var managedOptions = map[string]string{
	"name": "容器名固定为服务名", "rm": "容器由 JarPilot 管理，不能自动删除", "detach": "容器总是在后台运行", "restart": "崩溃重启由 JarPilot 的监管设置负责",
	"cidfile": "容器由 JarPilot 管理", "env-file": "请填到“环境变量”", "env": "请填到“环境变量”", "publish": "请填到“端口映射”", "volume": "请填到“目录挂载”",
	"network": "请填到“网络”", "net": "请填到“网络”", "memory": "请填到“内存上限”", "cpus": "请填到“CPU 上限”", "entrypoint": "请填到“入口程序”",
	"stop-timeout": "请填到“停止等待秒数”", "pull": "镜像在部署时已准备好", "help": "不是运行参数", "sig-proxy": "容器总是在后台运行", "attach": "容器总是在后台运行",
}

var shortOptions = map[string]string{
	"a": "attach", "c": "cpu-shares", "d": "detach", "e": "env", "h": "hostname", "i": "interactive", "l": "label", "m": "memory",
	"p": "publish", "P": "publish-all", "t": "tty", "u": "user", "v": "volume", "w": "workdir",
}

var switchOptions = map[string]bool{
	"init": true, "privileged": true, "read-only": true, "tty": true, "interactive": true, "oom-kill-disable": true, "publish-all": true,
	"no-healthcheck": true, "disable-content-trust": true, "no-hosts": true, "replace": true, "rootfs": true, "tls-verify": true,
	"rm": true, "detach": true, "sig-proxy": true, "quiet": true, "help": true,
}

// NormalizeOptions turns "--shm-size 1g -u app --init" into one "--name=value"
// per option, so that a stray word can never be taken for the image.
func NormalizeOptions(words []string) ([]string, error) {
	var out []string
	for i := 0; i < len(words); i++ {
		word := words[i]
		if word == "" {
			continue
		}
		if strings.ContainsAny(word, "\r\n\x00") {
			return nil, fmt.Errorf("其它参数不能换行")
		}
		var names []string
		value, hasValue := "", false
		switch {
		case strings.HasPrefix(word, "--") && len(word) > 2:
			name, rest, ok := strings.Cut(word[2:], "=")
			names, value, hasValue = []string{name}, rest, ok
		case strings.HasPrefix(word, "-") && len(word) > 1:
			letters := word[1:]
			// -it is two switches, -m2g and -u1000 are an option with its value.
			for j := 0; j < len(letters); j++ {
				name, ok := shortOptions[letters[j:j+1]]
				if !ok {
					return nil, fmt.Errorf("不认识的参数 %q", word)
				}
				names = append(names, name)
				if !switchOptions[name] {
					if rest := strings.TrimPrefix(letters[j+1:], "="); rest != "" {
						value, hasValue = rest, true
					}
					break
				}
			}
		default:
			return nil, fmt.Errorf("其它参数中的 %q 不是以 - 开头的选项", word)
		}
		for j, name := range names {
			if reason, managed := managedOptions[name]; managed {
				return nil, fmt.Errorf("其它参数中不能使用 --%s：%s", name, reason)
			}
			if switchOptions[name] && (j < len(names)-1 || !hasValue) {
				out = append(out, "--"+name)
				continue
			}
			if !hasValue {
				if i+1 >= len(words) {
					return nil, fmt.Errorf("参数 --%s 缺少值", name)
				}
				i++
				value = words[i]
			}
			out = append(out, "--"+name+"="+value)
		}
	}
	for _, option := range out {
		match := optionRe.FindStringSubmatch(option)
		if match == nil {
			return nil, fmt.Errorf("参数 %q 无效", option)
		}
		if match[1] == "label" && strings.HasPrefix(match[2], "io.jarpilot.") {
			return nil, fmt.Errorf("标签 io.jarpilot.* 由 JarPilot 使用")
		}
	}
	return out, nil
}

// ContainerEnvName reports names that can be passed through an env file.
func ContainerEnvName(name string) bool { return envNameRe.MatchString(name) }

func (c *Container) Validate() error {
	if c.Runtime != "" && c.Runtime != "docker" && c.Runtime != "podman" {
		return fmt.Errorf("未知的容器运行环境 %q", c.Runtime)
	}
	if !imageRefRe.MatchString(c.Image) {
		return fmt.Errorf("镜像名 %q 无效", c.Image)
	}
	if c.ImageID != "" && !imageIDRe.MatchString(c.ImageID) {
		return fmt.Errorf("镜像 ID %q 无效", c.ImageID)
	}
	if len(c.Ports) > containerListMax || len(c.Mounts) > containerListMax || len(c.Options) > containerListMax || len(c.Command) > containerListMax {
		return fmt.Errorf("端口、挂载、命令和其它参数各最多 %d 项", containerListMax)
	}
	for _, list := range [][]string{c.Ports, c.Mounts, c.Options, c.Command} {
		for _, value := range list {
			if len(value) > containerValueMax || strings.ContainsRune(value, 0) {
				return fmt.Errorf("容器参数过长或含无效字符")
			}
		}
	}
	if strings.HasPrefix(c.Entrypoint, "-") || strings.ContainsAny(c.Entrypoint, "\r\n\x00") || len(c.Entrypoint) > containerValueMax {
		return fmt.Errorf("入口程序 %q 无效", c.Entrypoint)
	}
	if c.Network != "" && !networkRe.MatchString(c.Network) {
		return fmt.Errorf("网络 %q 无效", c.Network)
	}
	if len(c.Ports) > 0 && (c.Network == "host" || c.Network == "none" || strings.HasPrefix(c.Network, "container:")) {
		return fmt.Errorf("网络为 %s 时不能映射端口，请清空端口映射", c.Network)
	}
	if c.Memory != "" && !memoryRe.MatchString(c.Memory) {
		return fmt.Errorf("内存上限 %q 无效，例如 512m、2g", c.Memory)
	}
	if c.CPUs != "" && !cpusRe.MatchString(c.CPUs) {
		return fmt.Errorf("CPU 上限 %q 无效，例如 0.5、2", c.CPUs)
	}
	if c.StopSeconds < 0 || c.StopSeconds > maxContainerStop {
		return fmt.Errorf("停止等待秒数须在 0–%d 之间", maxContainerStop)
	}
	taken := map[string]bool{}
	for _, value := range c.Ports {
		port, err := ParsePort(value)
		if err != nil {
			return err
		}
		for n := port.HostFrom; n <= port.HostTo; n++ {
			key := fmt.Sprintf("%s|%d|%s", port.HostIP, n, port.Protocol)
			if taken[key] {
				return fmt.Errorf("宿主机端口 %d/%s 映射了两次", n, port.Protocol)
			}
			taken[key] = true
		}
	}
	targets := map[string]bool{}
	for _, value := range c.Mounts {
		mount, err := ParseMount(value)
		if err != nil {
			return err
		}
		target := path.Clean(mount.Target)
		if targets[target] {
			return fmt.Errorf("容器内路径 %s 挂载了两次", target)
		}
		targets[target] = true
	}
	normalized, err := NormalizeOptions(c.Options)
	if err != nil {
		return err
	}
	if len(normalized) != len(c.Options) {
		return fmt.Errorf("其它参数须为 --名称=值 的形式")
	}
	if len(c.History) > ContainerHistoryMax {
		return fmt.Errorf("历史镜像最多 %d 个", ContainerHistoryMax)
	}
	for _, image := range c.History {
		if !imageRefRe.MatchString(image.Image) || !imageIDRe.MatchString(image.ImageID) {
			return fmt.Errorf("历史镜像 %q 无效", image.Image)
		}
	}
	return nil
}

func (s *ServiceSpec) validateContainer() error {
	if (s.Kind == KindContainer) != (s.Container != nil) {
		return fmt.Errorf("容器服务缺少容器配置，或普通服务带有容器配置")
	}
	if s.Container == nil {
		return nil
	}
	if len(s.Name) < 2 {
		return fmt.Errorf("容器服务名至少 2 个字符")
	}
	if s.JarPath != "" || len(s.Exec) > 0 || len(s.JvmOpts) > 0 || len(s.Args) > 0 || s.JavaHome != "" || s.FrontendOnly || len(s.WebDirs) > 0 {
		return fmt.Errorf("容器服务不能配置 JAR、启动命令、JDK 或前端目录")
	}
	if s.WorkDir != "" && !filepath.IsAbs(s.WorkDir) {
		return fmt.Errorf("服务目录必须是绝对路径")
	}
	for name, value := range s.Env {
		if !envNameRe.MatchString(name) || strings.ContainsRune(value, 0) {
			return fmt.Errorf("环境变量名 %q 无效", name)
		}
	}
	return s.Container.Validate()
}
