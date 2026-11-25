package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/spec"
)

// Containers are driven through the docker command line (or podman's, which
// takes the same arguments): it finds the daemon by itself, works with both and
// accepts every option an operator may need.

const (
	containerQueryTimeout = 15 * time.Second
	containerStartTimeout = 3 * time.Minute
	containerLoadTimeout  = 60 * time.Minute

	containerLabelService = "io.jarpilot.service"
	containerLabelBase    = "io.jarpilot.base" // data directory of the Agent that owns it
	containerLabelConfig  = "io.jarpilot.config"
	// A replaced container is kept under this suffix until its successor runs.
	containerOldSuffix = ".jp-old"
)

// Variables, for tests.
var (
	containerLookPath   = exec.LookPath
	containerExtraPaths = []string{"/usr/bin", "/usr/local/bin", "/snap/bin", "/opt/homebrew/bin"}
)

type containerRuntime struct {
	kind string // docker | podman
	path string
}

var errContainerRuntimeMissing = errors.New("本机没有安装 Docker 或 Podman")

// errContainerUnavailable means the daemon did not answer, so nothing is known
// about the containers.
var errContainerUnavailable = errors.New("容器服务不可用")

func findContainerRuntime(want string) (*containerRuntime, error) {
	for _, kind := range []string{"docker", "podman"} {
		if want != "" && want != kind {
			continue
		}
		if path, err := containerLookPath(kind); err == nil {
			if path, err = filepath.Abs(path); err == nil {
				return &containerRuntime{kind: programKind(kind, path), path: path}, nil
			}
		}
		// A service may run with a short PATH.
		for _, dir := range containerExtraPaths {
			path := filepath.Join(dir, kind)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
				return &containerRuntime{kind: programKind(kind, path), path: path}, nil
			}
		}
	}
	if want != "" {
		return nil, fmt.Errorf("本机没有找到 %s 程序", want)
	}
	return nil, errContainerRuntimeMissing
}

var containerKinds sync.Map // program path -> kind

// programKind recognizes podman installed under the name docker, which differs
// in how it signs in to a registry.
func programKind(name, path string) string {
	if name != "docker" {
		return name
	}
	if kind, ok := containerKinds.Load(path); ok {
		return kind.(string)
	}
	kind := "docker"
	rt := &containerRuntime{kind: kind, path: path}
	out, err := rt.run(containerQueryTimeout, "--version")
	if err != nil {
		return kind
	}
	if strings.Contains(strings.ToLower(out), "podman") {
		kind = "podman"
	}
	containerKinds.Store(path, kind)
	return kind
}

type containerCommandError struct {
	text        string // explained
	output      string // as printed
	unavailable bool
	missing     bool
}

func (e *containerCommandError) Error() string { return e.text }

func (e *containerCommandError) Is(target error) bool {
	return target == errContainerUnavailable && e.unavailable || target == os.ErrNotExist && e.missing
}

func (r *containerRuntime) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.path, args...)
	cmd.Env = append(os.Environ(), "DOCKER_CLI_HINTS=false")
	hideWindow(cmd)
	return cmd
}

func (r *containerRuntime) run(timeout time.Duration, args ...string) (string, error) {
	return r.runInput(timeout, "", args...)
}

func (r *containerRuntime) runInput(timeout time.Duration, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := r.command(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	cmd.WaitDelay = 3 * time.Second
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", &containerCommandError{text: fmt.Sprintf("%s %s 超过 %s 没有完成", r.kind, args[0], timeout), unavailable: true}
	}
	if err != nil {
		output := stderr.String()
		if strings.TrimSpace(output) == "" {
			output = stdout.String()
		}
		if strings.TrimSpace(output) == "" {
			output = err.Error()
		}
		return stdout.String(), r.explain(output)
	}
	return stdout.String(), nil
}

// explain puts a hint in front of the messages an operator is likely to meet.
func (r *containerRuntime) explain(output string) *containerCommandError {
	output = strings.TrimSpace(strings.ToValidUTF8(output, ""))
	lines := strings.Split(output, "\n")
	shown := lines[:0:0]
	for _, line := range lines {
		line = strings.TrimSpace(line)
		// Advice about the command line does not apply here.
		if line == "" || strings.HasPrefix(line, "See '") || strings.HasPrefix(line, "Run '") || strings.HasPrefix(line, "Usage:") {
			continue
		}
		shown = append(shown, line)
	}
	text := strings.Join(shown, "；")
	if len(text) > 800 {
		text = strings.ToValidUTF8(text[:800], "") + "…"
	}
	e := &containerCommandError{output: output, text: text}
	lower := strings.ToLower(output)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(lower, part) {
				return true
			}
		}
		return false
	}
	hint := ""
	switch {
	case has("permission denied while trying to connect", "dial unix /var/run/docker.sock: connect: permission denied"):
		hint, e.unavailable = "Agent 的系统账号没有使用 Docker 的权限，请用 root 运行 Agent，或把该账号加入 docker 组后重启 Agent", true
	case has("cannot connect to the docker daemon", "is the docker daemon running", "error during connect", "cannot connect to podman", "docker daemon is not running"):
		hint, e.unavailable = "Docker 没有运行或无法连接", true
	case has("no such container", "no such object", "no container with name or id", "no such image", "image not known", "no such volume"):
		e.missing = true
		if has("image") {
			hint = "本机没有这个镜像"
		} else {
			hint = "容器不存在"
		}
	case has("port is already allocated", "address already in use", "ports are not available"):
		hint = "宿主机端口已被占用"
	case has("no space left on device"):
		hint = "磁盘空间不足"
	case has("exec format error"):
		hint = "镜像与本机的 CPU 架构不符"
	case has("x509:", "certificate signed by unknown authority"):
		hint = "仓库证书不受信任，请在本机的 Docker 中配置该仓库的 CA 证书"
	case has("server gave http response to https client"):
		hint = "仓库没有使用 HTTPS，请在本机 Docker 的 insecure-registries 中加入该仓库"
	case has("pull access denied", "no basic auth credentials", "unauthorized", "authentication required", "access to the resource is denied", "denied:"):
		hint = "仓库拒绝访问：镜像不存在，或需要账号密码"
	case has("manifest unknown", "manifest for", "name unknown"):
		hint = "仓库中没有这个镜像或标签"
	case has("no matching manifest"):
		hint = "仓库中没有适合本机 CPU 架构的镜像"
	case has("no such host", "i/o timeout", "connection refused", "network is unreachable", "request canceled while waiting for connection", "context deadline exceeded"):
		hint = "无法连接仓库"
	case has("unknown flag", "unknown shorthand flag", "invalid argument"):
		hint = "容器参数无效"
	case has("mounts denied", "permission denied") && has("mount"):
		hint = "挂载被拒绝，请检查目录权限；启用 SELinux 的系统在挂载后加 :z"
	}
	if hint != "" {
		if e.text != "" {
			e.text = hint + "（" + e.text + "）"
		} else {
			e.text = hint
		}
	}
	if e.text == "" {
		e.text = r.kind + " 执行失败"
	}
	return e
}

// runCombined keeps the order of the two output streams.
func (r *containerRuntime) runCombined(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := r.command(ctx, args...)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		if output.Len() == 0 {
			output.WriteString(err.Error())
		}
		return "", r.explain(output.String())
	}
	return output.String(), nil
}

var ansiSequenceRe = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

type containerHostInfo struct {
	Version  string
	OS, Arch string
	LogJSON  bool // rotates with max-size/max-file
}

// host asks the daemon, which also shows whether it can be used at all.
func (r *containerRuntime) host() (containerHostInfo, error) {
	out, err := r.run(containerQueryTimeout, "info", "--format", "{{json .}}")
	if err != nil {
		return containerHostInfo{}, err
	}
	var info struct {
		ServerVersion, OSType, Architecture, LoggingDriver string
		ServerErrors                                       []string
		Host                                               struct {
			Arch, OS string
		}
		Version struct{ Version string }
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		return containerHostInfo{}, fmt.Errorf("无法读取 %s 的信息: %w", r.kind, err)
	}
	// An old docker client reports an unreachable daemon here, with exit code 0.
	if len(info.ServerErrors) > 0 && info.ServerVersion == "" {
		return containerHostInfo{}, r.explain(strings.Join(info.ServerErrors, "\n"))
	}
	host := containerHostInfo{Version: info.ServerVersion, OS: info.OSType, Arch: info.Architecture, LogJSON: info.LoggingDriver == "json-file" || info.LoggingDriver == "local"}
	if host.Version == "" {
		host.Version, host.OS, host.Arch = info.Version.Version, info.Host.OS, info.Host.Arch
	}
	host.Arch = containerArch(host.Arch)
	return host, nil
}

// containerArch translates the kernel's name for a CPU into the one images use.
func containerArch(name string) string {
	switch name {
	case "x86_64":
		return "amd64"
	case "aarch64", "arm64/v8":
		return "arm64"
	case "i386", "i686":
		return "386"
	case "armv7l", "armv6l":
		return "arm"
	case "loongarch64":
		return "loong64"
	case "mips64el":
		return "mips64le"
	}
	return name
}

type containerInspect struct {
	ID      string `json:"Id"`
	Name    string
	Image   string // ID
	LogPath string
	State   struct {
		Status                     string
		Running, Paused, OOMKilled bool
		Pid, ExitCode              int
		Error                      string
		StartedAt                  time.Time
		Health                     *struct{ Status string }
		Healthcheck                *struct{ Status string } // older podman
	}
	Config struct {
		Image  string
		Labels map[string]string
	}
	Mounts []struct{ Type, Name, Source, Destination string }
}

func (i *containerInspect) health() string {
	switch {
	case i.State.Health != nil && i.State.Health.Status != "" && i.State.Health.Status != "none":
		return i.State.Health.Status
	case i.State.Healthcheck != nil:
		return i.State.Healthcheck.Status
	}
	return ""
}

func (i *containerInspect) imageID() string { return fullImageID(i.Image) }

func fullImageID(id string) string {
	if id != "" && !strings.Contains(id, ":") {
		return "sha256:" + id
	}
	return id
}

// inspect returns an error that is os.ErrNotExist if there is no such container.
func (r *containerRuntime) inspect(name string) (*containerInspect, error) {
	out, err := r.run(containerQueryTimeout, "container", "inspect", name)
	if err != nil {
		return nil, err
	}
	var list []containerInspect
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("无法读取容器 %s 的状态: %w", name, err)
	}
	if len(list) == 0 {
		return nil, &containerCommandError{text: "容器 " + name + " 不存在", missing: true}
	}
	return &list[0], nil
}

type imageInspect struct {
	ID           string `json:"Id"`
	RepoTags     []string
	Os           string
	Architecture string
	Size         int64
	Config       struct {
		ExposedPorts map[string]struct{}
		Volumes      map[string]struct{}
	}
}

func (r *containerRuntime) inspectImage(ref string) (*imageInspect, error) {
	out, err := r.run(containerQueryTimeout, "image", "inspect", ref)
	if err != nil {
		return nil, err
	}
	var list []imageInspect
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("无法读取镜像 %s 的信息: %w", ref, err)
	}
	if len(list) == 0 {
		return nil, &containerCommandError{text: "本机没有镜像 " + ref, missing: true}
	}
	list[0].ID = fullImageID(list[0].ID)
	return &list[0], nil
}

func sortedKeys(values map[string]struct{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// checkImagePlatform rejects an image the machine cannot run before anything is
// replaced. Emulation, as Docker Desktop and binfmt handlers offer, is allowed.
func (r *containerRuntime) checkImagePlatform(image *imageInspect, host containerHostInfo, options []string) error {
	for _, option := range options {
		if strings.HasPrefix(option, "--platform=") {
			return nil
		}
	}
	if image.Os != "" && host.OS != "" && image.Os != host.OS {
		return fmt.Errorf("镜像用于 %s，本机的容器环境是 %s", image.Os, host.OS)
	}
	want := containerArch(image.Architecture)
	if want == "" || host.Arch == "" || want == host.Arch || runtime.GOOS != "linux" || want == "386" && host.Arch == "amd64" || want == "arm" && host.Arch == "arm64" {
		return nil
	}
	if handlers, _ := filepath.Glob("/proc/sys/fs/binfmt_misc/qemu-*"); len(handlers) > 0 {
		return nil
	}
	return fmt.Errorf("镜像是 %s/%s 架构，本机是 %s/%s，无法运行；请换成 %s 的镜像", image.Os, image.Architecture, host.OS, host.Arch, host.Arch)
}

// imageReference prefers the readable name while it still means the pinned image.
func (r *containerRuntime) imageReference(c *spec.Container) (string, error) {
	if c.ImageID == "" {
		if _, err := r.inspectImage(c.Image); err != nil {
			return "", err
		}
		return c.Image, nil
	}
	if image, err := r.inspectImage(c.Image); err == nil && image.ID == c.ImageID {
		return c.Image, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if _, err := r.inspectImage(c.ImageID); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("镜像 %s（%s）已从本机删除，请在“修改 → 镜像”里重新上传或拉取", c.Image, shortImageID(c.ImageID))
		}
		return "", err
	}
	return c.ImageID, nil
}

func shortImageID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}
