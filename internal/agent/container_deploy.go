package agent

import (
	"archive/tar"
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/spec"
)

// keepContainerFields leaves the image of a container service to its own
// operations: an edited definition may be based on an older state.
func keepContainerFields(next, current *ServiceSpec) error {
	if (next.Container == nil) != (current.Container == nil) {
		return fmt.Errorf("不能在容器服务与其它服务之间切换，请删除后重新部署")
	}
	if next.Container == nil {
		return nil
	}
	c := *next.Container
	c.Runtime, c.Image, c.ImageID, c.History = current.Container.Runtime, current.Container.Image, current.Container.ImageID, current.Container.History
	next.Container = &c
	if next.WorkDir == "" {
		next.WorkDir = current.WorkDir
	}
	return next.Validate()
}

// ContainerInfo reports whether containers can run here and what there is.
func (c *Connector) ContainerInfo(p proto.ContainerInfoPayload) (*proto.ContainerInfo, error) {
	info := &proto.ContainerInfo{Images: []proto.ContainerImageInfo{}, Networks: []string{}, Containers: []proto.ContainerSummary{}}
	rt, err := findContainerRuntime("")
	if err != nil {
		info.Reason = err.Error()
		return info, nil
	}
	info.Runtime = rt.kind
	host, err := rt.host()
	if err != nil {
		info.Reason = err.Error()
		return info, nil
	}
	info.Available, info.Version, info.OS, info.Arch = true, host.Version, host.OS, host.Arch
	if p.Image != "" {
		if !spec.ValidImageRef(p.Image) {
			return nil, fmt.Errorf("镜像名 %q 无效", p.Image)
		}
		image, err := rt.inspectImage(p.Image)
		if err != nil {
			return nil, err
		}
		info.Detail = &proto.ContainerImageDetail{Image: p.Image, ImageID: image.ID, Size: image.Size, Arch: image.Architecture,
			Ports: sortedKeys(image.Config.ExposedPorts), Volumes: sortedKeys(image.Config.Volumes)}
		return info, nil
	}
	out, err := rt.run(containerQueryTimeout, "images", "--no-trunc", "--format", "{{.Repository}}\t{{.Tag}}\t{{.ID}}\t{{.Size}}")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(fields) != 4 || fields[2] == "" {
			continue
		}
		image := proto.ContainerImageInfo{ImageID: fullImageID(fields[2]), Size: fields[3]}
		if fields[0] != "<none>" && fields[1] != "<none>" {
			image.Image = fields[0] + ":" + fields[1]
		}
		info.Images = append(info.Images, image)
	}
	if out, err := rt.run(containerQueryTimeout, "network", "ls", "--format", "{{.Name}}"); err == nil {
		for _, name := range strings.Fields(out) {
			if name != "bridge" && name != "podman" {
				info.Networks = append(info.Networks, name)
			}
		}
		sort.Strings(info.Networks)
	}
	out, err = rt.run(containerQueryTimeout, "ps", "-a", "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	own, err := rt.run(containerQueryTimeout, "ps", "-a", "--filter", "label="+containerLabelBase+"="+c.paths.containerBase(), "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	ours := map[string]bool{}
	for _, name := range strings.Fields(own) {
		ours[name] = true
	}
	for _, name := range strings.Fields(out) {
		_, err := c.mgr.Get(name)
		// Ours without a service: left behind when the service was removed.
		info.Containers = append(info.Containers, proto.ContainerSummary{Name: name, Orphan: ours[name] && err != nil && !strings.HasSuffix(name, containerOldSuffix)})
	}
	return info, nil
}

// ContainerDeploy makes the image available, registers the service and, if
// asked to, starts it.
func (c *Connector) ContainerDeploy(p proto.ContainerDeployPayload, downloaders ...fileDownloader) (map[string]any, error) {
	sp := p.Spec
	sp.Kind = spec.KindContainer
	if sp.Container == nil {
		return nil, fmt.Errorf("缺少容器配置")
	}
	container := *sp.Container
	sp.Container = &container
	container.ImageID, container.History, container.Runtime = "", nil, ""
	if len(sp.Name) > 128 || !nameRe.MatchString(sp.Name) {
		return nil, fmt.Errorf("无效的服务名")
	}
	if _, err := c.mgr.Get(sp.Name); err == nil {
		return nil, fmt.Errorf("服务 %q 已存在", sp.Name)
	}
	sp.WorkDir = filepath.Join(c.paths.AppsDir(), sp.Name)
	// The image name may only be known after the import.
	check := sp
	checked := container
	check.Container = &checked
	if checked.Image == "" {
		checked.Image = "pending"
	}
	if err := check.Validate(); err != nil {
		return nil, err
	}
	rt, err := findContainerRuntime("")
	if err != nil {
		return nil, err
	}
	host, err := rt.host()
	if err != nil {
		return nil, err
	}
	old, err := rt.inspect(sp.Name)
	switch {
	case errors.Is(err, os.ErrNotExist):
		old = nil
	case err != nil:
		return nil, err
	case !ownsContainer(c.paths, sp.Name, old):
		return nil, fmt.Errorf("本机已有同名容器 %s，请换一个服务名", sp.Name)
	case !p.Replace:
		return nil, fmt.Errorf("本机保留着同名的旧容器 %s（移除服务时留下的），请换一个服务名，或勾选“删除同名旧容器”", sp.Name)
	}
	image, ref, err := c.obtainImage(rt, host, p.ContainerSource, container.Image, container.Options, downloaders...)
	if err != nil {
		return nil, err
	}
	container.Runtime, container.Image, container.ImageID = rt.kind, ref, image.ID
	if err := sp.Validate(); err != nil {
		return nil, err
	}
	warnings := containerWarnings(&sp, image)
	if old == nil {
		if err := portsFree(container.Ports); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(sp.WorkDir, 0o755); err != nil {
		return nil, err
	}
	if old != nil {
		if _, err := rt.run(containerStartTimeout, "rm", "-f", old.ID); err != nil {
			return nil, fmt.Errorf("删除旧容器失败: %w", err)
		}
	}
	if err := c.mgr.Add(&sp); err != nil {
		return nil, err
	}
	log.Printf("已登记容器服务 %s，镜像 %s", sp.Name, ref)
	result := map[string]any{"result": "installed", "name": sp.Name, "image": ref, "image_id": image.ID, "path": sp.WorkDir, "started": false, "warnings": warnings}
	if p.Start {
		if err := c.mgr.StartWithDependencies(sp.Name); err != nil {
			result["start_error"] = err.Error()
		} else if err := c.waitContainerStart(sp.Name); err != nil {
			result["start_error"] = err.Error()
		} else {
			result["started"] = true
		}
	}
	return result, nil
}

// waitContainerStart catches what goes wrong right away; the service list shows
// the rest.
func (c *Connector) waitContainerStart(name string) error {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return err
	}
	var since time.Time
	for deadline := time.Now().Add(containerStartWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		state, lastErr, _ := sup.startState()
		switch state {
		case StateRunning:
			if since.IsZero() {
				since = time.Now()
			} else if time.Since(since) >= containerStartStable {
				return nil
			}
		case StateBackoff, StateFailed, StateStopped:
			return errors.New(lastErr)
		default:
			since = time.Time{}
		}
	}
	return nil
}

// Variables, for tests.
var (
	containerStartWait   = 60 * time.Second
	containerStartStable = 3 * time.Second
	containerVerifyTime  = 10 * time.Second
)

// ContainerUpdate runs the service on another image. The previous container is
// kept until the new one has proved itself and comes back if it does not.
func (c *Connector) ContainerUpdate(name string, p proto.ContainerUpdatePayload, downloaders ...fileDownloader) (map[string]any, error) {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	before := sup.Spec()
	if before.Container == nil {
		return nil, fmt.Errorf("服务 %s 不是容器服务", name)
	}
	rt, err := findContainerRuntime(before.Container.Runtime)
	if err != nil {
		return nil, err
	}
	host, err := rt.host()
	if err != nil {
		return nil, err
	}
	var image *imageInspect
	var ref string
	if p.HistoryID != "" {
		for _, item := range before.Container.History {
			if item.ImageID == p.HistoryID {
				ref = item.Image
			}
		}
		if ref == "" {
			return nil, fmt.Errorf("历史镜像 %s 不存在", shortImageID(p.HistoryID))
		}
		if image, err = rt.inspectImage(p.HistoryID); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("历史镜像 %s 已从本机删除", ref)
			}
			return nil, err
		}
	} else {
		if image, ref, err = c.obtainImage(rt, host, p.ContainerSource, p.Image, before.Container.Options, downloaders...); err != nil {
			return nil, err
		}
	}
	if err := c.mgr.EnsureDependencies(name); err != nil {
		return nil, err
	}
	if err := sup.beginDeployment(); err != nil {
		return nil, err
	}
	defer sup.endDeployment()
	before = sup.Spec() // may have been edited meanwhile
	previous := before.Container
	if image.ID == previous.ImageID && ref == previous.Image {
		return nil, fmt.Errorf("镜像 %s 与当前版本相同，没有更新", ref)
	}
	next := *before
	container := *previous
	container.Image, container.ImageID = ref, image.ID
	container.History = containerHistory(previous, image.ID)
	next.Container = &container
	if err := next.Validate(); err != nil {
		return nil, err
	}
	status := sup.Status()
	if !supIsActive(status) {
		if err := c.mgr.setContainerSpec(sup, &next); err != nil {
			return nil, err
		}
		return map[string]any{"result": "ok", "image": ref, "image_id": image.ID, "started": false}, nil
	}
	if err := sup.deploymentStop(); err != nil {
		return nil, fmt.Errorf("停止服务失败，没有更新: %w", err)
	}
	if err := c.mgr.setContainerSpec(sup, &next); err != nil {
		_ = sup.deploymentStart()
		return nil, err
	}
	sup.setKeepOldContainer(true)
	defer sup.setKeepOldContainer(false)
	err = sup.deploymentStart()
	if err == nil {
		err = waitForContainer(sup, &next, sup.Status().Restarts)
	}
	if err != nil {
		if restoreErr := c.restoreContainer(rt, sup, before); restoreErr != nil {
			return nil, fmt.Errorf("新镜像没有正常运行: %v；恢复原容器也失败: %w", err, restoreErr)
		}
		return nil, fmt.Errorf("新镜像没有正常运行，已恢复原来的容器: %w", err)
	}
	if old, err := rt.inspect(name + containerOldSuffix); err == nil && ownsContainer(c.paths, name, old) {
		if _, err := rt.run(containerStartTimeout, "rm", old.ID); err != nil {
			log.Printf("删除服务 %s 的旧容器失败: %v", name, err)
		}
	}
	log.Printf("容器服务 %s 已更新到 %s", name, ref)
	return map[string]any{"result": "ok", "image": ref, "image_id": image.ID, "started": true}, nil
}

func containerHistory(previous *ContainerSpec, newID string) []spec.ContainerImage {
	var history []spec.ContainerImage
	if previous.ImageID != "" && previous.ImageID != newID {
		history = append(history, spec.ContainerImage{Image: previous.Image, ImageID: previous.ImageID, At: time.Now().Format("2006-01-02 15:04:05")})
	}
	for _, item := range previous.History {
		if item.ImageID != newID && item.ImageID != previous.ImageID && len(history) < spec.ContainerHistoryMax {
			history = append(history, item)
		}
	}
	return history
}

// restoreContainer brings back the container that was put aside.
func (c *Connector) restoreContainer(rt *containerRuntime, sup *Supervisor, before *ServiceSpec) error {
	_ = sup.deploymentStop()
	name := before.Name
	if old, err := rt.inspect(name + containerOldSuffix); err == nil && ownsContainer(c.paths, name, old) {
		if failed, err := rt.inspect(name); err == nil && ownsContainer(c.paths, name, failed) {
			if _, err := rt.run(containerStartTimeout, "rm", "-f", failed.ID); err != nil {
				return err
			}
		}
		if _, err := rt.run(containerQueryTimeout, "rename", old.ID, name); err != nil {
			return err
		}
	}
	if err := c.mgr.setContainerSpec(sup, before); err != nil {
		return err
	}
	if err := sup.deploymentStart(); err != nil {
		return err
	}
	for deadline := time.Now().Add(containerStartWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		switch state, lastErr, _ := sup.startState(); state {
		case StateRunning:
			return nil
		case StateBackoff, StateFailed, StateStopped:
			return errors.New(lastErr)
		}
	}
	return fmt.Errorf("等待原容器启动超时")
}

// waitForContainer is waitForDeployment for containers, whose process need not
// be visible.
func waitForContainer(sup *Supervisor, sp *ServiceSpec, previousRestarts int) error {
	limit := time.Minute
	if sp.HealthCheck != nil {
		if grace := time.Duration(sp.HealthCheck.StartupGraceSeconds) * time.Second; grace > 0 {
			limit += grace
		}
	}
	if sp.DeployTimeoutSeconds > 0 {
		limit = time.Duration(sp.DeployTimeoutSeconds) * time.Second
	}
	var since time.Time
	for deadline := time.Now().Add(limit); ; time.Sleep(250 * time.Millisecond) {
		status := sup.Status()
		switch {
		case status.Restarts > previousRestarts, status.State == StateFailed, status.State == StateBackoff, status.State == StateStopped:
			return errors.New(status.LastError)
		case status.State == StateRunning:
			if since.IsZero() {
				since = time.Now()
			}
			stable := time.Since(since) >= containerVerifyTime
			sup.mu.Lock()
			health := ""
			if sup.container != nil {
				health = sup.container.health
			}
			sup.mu.Unlock()
			switch {
			case sp.HealthCheck != nil:
				if time.Since(since) >= 2*time.Second && checkHealth(sp.HealthCheck) {
					return nil
				}
			case health == "unhealthy":
				return fmt.Errorf("镜像自带的健康检查没有通过")
			case health == "starting": // up to the limit
			case health == "healthy", stable:
				return nil
			}
		}
		if time.Now().After(deadline) {
			if sp.HealthCheck != nil {
				return fmt.Errorf("等待健康检查通过超时（%s %s）", sp.HealthCheck.Type, sp.HealthCheck.Target)
			}
			if !since.IsZero() {
				return nil // running, its own check has a long start period
			}
			return fmt.Errorf("等待容器启动超时")
		}
	}
}

func (s *Supervisor) setKeepOldContainer(keep bool) {
	s.mu.Lock()
	s.keepOldContainer = keep
	s.mu.Unlock()
}

// setContainerSpec replaces the definition while a deployment holds the service.
func (m *Manager) setContainerSpec(sup *Supervisor, sp *ServiceSpec) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading {
		return fmt.Errorf("Agent 正在升级，服务变更已暂停")
	}
	if m.sups[sp.Name] != sup {
		return fmt.Errorf("服务 %s 已被删除", sp.Name)
	}
	if err := SaveServiceSpec(m.paths.ServiceSpec(sp.Name), sp); err != nil {
		return err
	}
	sup.SetSpec(sp)
	return nil
}

// obtainImage makes an image available and returns it with the name to use.
func (c *Connector) obtainImage(rt *containerRuntime, host containerHostInfo, source proto.ContainerSource, want string, options []string, downloaders ...fileDownloader) (*imageInspect, string, error) {
	if want != "" && !spec.ValidImageRef(want) {
		return nil, "", fmt.Errorf("镜像名 %q 无效", want)
	}
	ref := want
	switch source.Type {
	case "local":
		if want == "" {
			return nil, "", fmt.Errorf("请选择本机上的镜像")
		}
	case "pull":
		if want == "" {
			return nil, "", fmt.Errorf("请填写要拉取的镜像")
		}
		if err := rt.pull(want, source.Username, source.Password, options); err != nil {
			return nil, "", err
		}
	case "path":
		info, err := os.Stat(source.Path)
		if !filepath.IsAbs(source.Path) || err != nil || !info.Mode().IsRegular() {
			return nil, "", fmt.Errorf("目标机器上没有镜像包 %q，请填写绝对路径", source.Path)
		}
		if ref, err = rt.load(source.Path, want); err != nil {
			return nil, "", err
		}
	case "upload":
		if source.Size <= 0 || source.Size > proto.MaxFileSize {
			return nil, "", fmt.Errorf("镜像包大小无效")
		}
		if err := os.MkdirAll(c.paths.AppsDir(), 0o755); err != nil {
			return nil, "", err
		}
		staging, err := os.MkdirTemp(c.paths.AppsDir(), ".tmp-container-")
		if err != nil {
			return nil, "", err
		}
		defer retryWindows(func() error { return os.RemoveAll(staging) })
		file := filepath.Join(staging, "image.tar")
		if err := c.downloadPayload(source.FileID, file, source.SHA256, source.Size, source.TransferID, source.DownloadBaseURL, downloaders...); err != nil {
			return nil, "", err
		}
		if ref, err = rt.load(file, want); err != nil {
			return nil, "", err
		}
	default:
		return nil, "", fmt.Errorf("未知的镜像来源 %q", source.Type)
	}
	image, err := rt.inspectImage(ref)
	if err != nil {
		return nil, "", err
	}
	if err := rt.checkImagePlatform(image, host, options); err != nil {
		return nil, "", err
	}
	return image, ref, nil
}

// pull signs in, if needed, with a configuration of its own that is deleted
// afterwards: the password is not left on the machine.
func (r *containerRuntime) pull(ref, username, password string, options []string) error {
	prefix, suffix := []string{}, []string{}
	if username != "" || password != "" {
		if username == "" || strings.HasPrefix(username, "-") || strings.ContainsAny(username+password, "\r\n\x00") {
			return fmt.Errorf("仓库账号或密码无效")
		}
		dir, err := os.MkdirTemp("", "jarpilot-registry-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		login := []string{"login", "--username", username, "--password-stdin"}
		if r.kind == "podman" {
			suffix = []string{"--authfile", filepath.Join(dir, "auth.json")}
			login = append(login, suffix...)
		} else {
			prefix = []string{"--config", dir}
			login = append(append([]string{}, prefix...), login...)
		}
		if registry := imageRegistry(ref); registry != "" {
			login = append(login, registry)
		}
		if _, err := r.runInput(2*time.Minute, password, login...); err != nil {
			return fmt.Errorf("登录镜像仓库失败: %w", err)
		}
	}
	args := append(append(prefix, "pull"), suffix...)
	for _, option := range options {
		if strings.HasPrefix(option, "--platform=") {
			args = append(args, option)
		}
	}
	if _, err := r.run(containerLoadTimeout, append(args, ref)...); err != nil {
		return fmt.Errorf("拉取镜像失败: %w", err)
	}
	return nil
}

// imageRegistry returns the host part of a reference, "" for Docker Hub.
func imageRegistry(ref string) string {
	host, _, ok := strings.Cut(ref, "/")
	if !ok || !strings.ContainsAny(host, ".:") && host != "localhost" {
		return ""
	}
	return host
}

// load imports an archive and returns the image to use: the wanted one, or the
// only one there is.
func (r *containerRuntime) load(file, want string) (string, error) {
	out, err := r.run(containerLoadTimeout, "load", "-i", file)
	if err != nil {
		if reason := describeImageArchive(file); reason != "" {
			return "", fmt.Errorf("导入镜像包失败: %s", reason)
		}
		return "", fmt.Errorf("导入镜像包失败: %w", err)
	}
	names, ids := loadedImages(out)
	if len(names) == 0 && len(ids) == 0 {
		return "", fmt.Errorf("镜像包已导入，但无法识别其中的镜像: %s", strings.TrimSpace(out))
	}
	if want != "" {
		for _, name := range names {
			if sameImageName(name, want) {
				return name, nil
			}
		}
		// An archive saved by ID has no name; give it the wanted one.
		if len(names) == 0 && len(ids) == 1 {
			if _, err := r.run(containerQueryTimeout, "tag", ids[0], want); err != nil {
				return "", err
			}
			return want, nil
		}
		return "", fmt.Errorf("镜像包里没有 %s，其中的镜像是：%s", want, strings.Join(append(names, ids...), "、"))
	}
	switch {
	case len(names) == 1:
		return names[0], nil
	case len(names) == 0 && len(ids) == 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("镜像包里有多个镜像，请在“镜像名”里填写要运行的一个：%s", strings.Join(append(names, ids...), "、"))
}

func loadedImages(output string) (names, ids []string) {
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		// Case by case: "Loaded image:", "Loaded image ID:", podman's "Loaded image(s):"
		if !strings.HasPrefix(line, "Loaded image") {
			continue
		}
		_, rest, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		for _, item := range strings.Split(rest, ",") {
			item = strings.TrimSpace(item)
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			if spec.ValidImageID(fullImageID(item)) {
				ids = append(ids, fullImageID(item))
			} else {
				names = append(names, item)
			}
		}
	}
	return names, ids
}

func sameImageName(a, b string) bool { return canonicalImageName(a) == canonicalImageName(b) }

func canonicalImageName(ref string) string {
	if strings.Contains(ref, "@") {
		return ref
	}
	last := ref[strings.LastIndexByte(ref, '/')+1:]
	if !strings.Contains(last, ":") {
		ref += ":latest"
	}
	for _, prefix := range []string{"docker.io/library/", "docker.io/", "localhost/"} {
		ref = strings.TrimPrefix(ref, prefix)
	}
	return ref
}

// describeImageArchive explains why a file cannot be imported, if it can tell.
func describeImageArchive(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 6)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	var reader io.Reader = f
	switch {
	case strings.HasPrefix(string(head), "\x1f\x8b"):
		gz, err := gzip.NewReader(bufio.NewReader(f))
		if err != nil {
			return "文件已损坏，不是完整的 gzip"
		}
		reader = gz
	case strings.HasPrefix(string(head), "BZh"):
		reader = bzip2.NewReader(bufio.NewReader(f))
	case strings.HasPrefix(string(head), "\x28\xb5\x2f\xfd"), strings.HasPrefix(string(head), "\xfd7zXZ"):
		return ""
	case strings.HasPrefix(string(head), "PK\x03\x04"):
		return "这是 zip 文件，请解压后上传其中的 .tar 镜像包"
	}
	archive := tar.NewReader(reader)
	deadline := time.Now().Add(time.Minute)
	for entries := 0; time.Now().Before(deadline); entries++ {
		header, err := archive.Next()
		if err == io.EOF {
			return "这不是 docker save 导出的镜像包；如果是 docker export 导出的容器文件系统，请在原机器改用 docker save"
		}
		if err != nil {
			if entries == 0 {
				return "这不是 tar 镜像包，请上传 docker save 导出的 .tar 或 .tar.gz"
			}
			return "镜像包已损坏或不完整"
		}
		switch strings.TrimPrefix(header.Name, "./") {
		case "manifest.json", "index.json", "oci-layout", "repositories":
			return "" // an image after all, so Docker knows better
		}
	}
	return ""
}

// portsFree finds a conflict before the service is registered. Ports that need
// privileges the Agent lacks are left to Docker.
func portsFree(ports []string) error {
	for _, value := range ports {
		port, err := spec.ParsePort(value)
		if err != nil {
			return err
		}
		if port.HostTo-port.HostFrom > 50 {
			continue
		}
		for n := port.HostFrom; n <= port.HostTo; n++ {
			address := net.JoinHostPort(port.HostIP, fmt.Sprint(n))
			switch port.Protocol {
			case "tcp":
				ln, listenErr := net.Listen("tcp", address)
				if listenErr == nil {
					_ = ln.Close()
				}
				err = listenErr
			case "udp":
				conn, listenErr := net.ListenPacket("udp", address)
				if listenErr == nil {
					_ = conn.Close()
				}
				err = listenErr
			}
			if errors.Is(err, syscall.EADDRINUSE) {
				return fmt.Errorf("宿主机端口 %d/%s 已被占用，请换一个端口", n, port.Protocol)
			}
		}
	}
	return nil
}

// containerWarnings points out data that would not outlive the container.
func containerWarnings(sp *ServiceSpec, image *imageInspect) []string {
	mounted := map[string]bool{}
	for _, value := range sp.Container.Mounts {
		if mount, err := spec.ParseMount(value); err == nil {
			mounted[filepath.ToSlash(filepath.Clean(mount.Target))] = true
		}
	}
	warnings := []string{}
	for _, volume := range sortedKeys(image.Config.Volumes) {
		covered := false
		for target := range mounted {
			covered = covered || target == volume || strings.HasPrefix(volume, strings.TrimSuffix(target, "/")+"/")
		}
		if !covered {
			warnings = append(warnings, fmt.Sprintf("镜像声明了数据目录 %s 但没有挂载：数据存放在匿名卷里，删除容器后不易找回，建议在“目录挂载”中指定", volume))
		}
	}
	return warnings
}
