package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/logfile"
	"jarpilot/internal/proto"
	"jarpilot/internal/spec"
)

// A container service has no process of the Agent's: the container belongs to
// Docker and lives on while the Agent restarts or is upgraded. The Agent starts
// and stops it, restarts it after a crash (Docker's own restart policy is off,
// so that there is one place to decide) and finds it again by its labels.

// Variables, for tests.
var (
	containerTick          = time.Second
	containerInspectSlow   = time.Minute      // the process is visible
	containerInspectHealth = 15 * time.Second // the image has a health check
	containerInspectFast   = 5 * time.Second  // nothing but Docker can tell
	containerInspectEarly  = 15 * time.Second // after a start, when that is asked every time
	containerDaemonWait    = 90 * time.Second // a restart of Docker
)

type containerRun struct {
	runtime   *containerRuntime
	id        string
	image     string
	pid       int
	identity  string // of pid, if it is visible
	startedAt time.Time
	health    string // of the image's own check, "" without one
}

// containerStopError leaves the service unsupervised; the container goes on.
type containerStopError struct{ err error }

func (e *containerStopError) Error() string { return "停止容器失败: " + e.err.Error() }
func (e *containerStopError) Unwrap() error { return e.err }

func containerStopSeconds(c *ContainerSpec) int {
	if c.StopSeconds > 0 {
		return c.StopSeconds
	}
	return spec.DefaultContainerStop
}

func (p Paths) containerBase() string {
	if abs, err := filepath.Abs(p.Base); err == nil {
		return abs
	}
	return p.Base
}

func ownsContainer(paths Paths, name string, info *containerInspect) bool {
	return info.Config.Labels[containerLabelService] == name && info.Config.Labels[containerLabelBase] == paths.containerBase()
}

// containerConfigHash changes with everything that needs a new container.
func containerConfigHash(s *ServiceSpec) string {
	c := *s.Container
	c.History, c.Runtime = nil, ""
	if c.ImageID != "" {
		c.Image = ""
	}
	data, _ := json.Marshal(struct {
		Version   int
		Container ContainerSpec
		Env       map[string]string
		WorkDir   string
	}{1, c, s.Env, s.WorkDir})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func (s *Supervisor) runContainer(stopCh, detachCh chan struct{}) error {
	s.mu.Lock()
	run, sp := s.container, s.spec
	if run == nil {
		s.state, s.healthy = StateStarting, nil
	}
	s.mu.Unlock()
	if run == nil {
		if sp.Container == nil {
			return fmt.Errorf("服务 %s 不是容器服务", sp.Name)
		}
		var err error
		if run, err = s.startContainer(sp); err != nil {
			return err
		}
		s.mu.Lock()
		s.container, s.startedAt, s.state = run, run.startedAt, StateRunning
		s.mu.Unlock()
		log.Printf("服务 %s 的容器 %s 已运行", sp.Name, shortImageID(run.id))
	}
	return s.monitorContainer(run, sp, stopCh, detachCh)
}

func newContainerRun(rt *containerRuntime, info *containerInspect) *containerRun {
	run := &containerRun{runtime: rt, id: info.ID, image: info.Config.Image}
	run.update(info)
	return run
}

func (r *containerRun) update(info *containerInspect) {
	r.health = info.health()
	if r.pid == info.State.Pid && r.identity != "" && r.startedAt.Equal(info.State.StartedAt) {
		return
	}
	r.pid, r.identity, r.startedAt = info.State.Pid, "", info.State.StartedAt
	if r.startedAt.IsZero() {
		r.startedAt = time.Now()
	}
	if containerHostPID(r.pid) {
		if identity, err := processIdentity(r.pid); err == nil {
			r.identity = identity
		}
	}
}

// visible and alive are told apart: without a visible process only Docker knows.
func (r *containerRun) process() (visible, alive bool) {
	if r.identity == "" {
		return false, false
	}
	identity, err := processIdentity(r.pid)
	return true, err == nil && identity == r.identity
}

// startContainer makes the service's container run: the one that exists if it
// was made from the same configuration, otherwise a new one in its place.
func (s *Supervisor) startContainer(sp *ServiceSpec) (*containerRun, error) {
	rt, err := findContainerRuntime(sp.Container.Runtime)
	if err != nil {
		return nil, err
	}
	current, err := rt.inspect(sp.Name)
	if errors.Is(err, os.ErrNotExist) {
		current = nil
	} else if err != nil {
		return nil, err
	}
	if current == nil {
		// Interrupted between making room for a new container and starting it.
		if old, oldErr := rt.inspect(sp.Name + containerOldSuffix); oldErr == nil && ownsContainer(s.paths, sp.Name, old) {
			if _, err := rt.run(containerQueryTimeout, "rename", old.ID, sp.Name); err != nil {
				return nil, err
			}
			current = old
		}
	}
	if current != nil && !ownsContainer(s.paths, sp.Name, current) {
		return nil, fmt.Errorf("本机已有同名容器 %s，不是由这个 Agent 创建的；请先处理该容器，或换一个服务名", sp.Name)
	}
	s.noteServiceLog(sp.Name, "starting container "+sp.Name+" at "+time.Now().Format(time.RFC3339))
	switch {
	case current != nil && current.State.Running:
		// Found running: taken over as it is, a changed configuration applies
		// at the next restart.
		if current.State.Paused {
			if _, err := rt.run(containerQueryTimeout, "unpause", current.ID); err != nil {
				return nil, err
			}
		}
	case current != nil && current.Config.Labels[containerLabelConfig] == containerConfigHash(sp):
		if err := prepareMounts(sp); err != nil {
			return nil, err
		}
		if _, err := rt.run(containerStartTimeout, "start", current.ID); err != nil {
			return nil, fmt.Errorf("启动容器失败: %w", err)
		}
	default:
		if err := s.replaceContainer(rt, sp, current); err != nil {
			return nil, err
		}
	}
	info, err := rt.inspect(sp.Name)
	if err != nil {
		return nil, err
	}
	if !info.State.Running {
		return nil, s.containerExit(rt, info, 0)
	}
	return newContainerRun(rt, info), nil
}

// replaceContainer creates and starts a container. The previous one is put
// aside first and only deleted when its successor has started, so that a wrong
// setting loses nothing.
func (s *Supervisor) replaceContainer(rt *containerRuntime, sp *ServiceSpec, old *containerInspect) error {
	if err := prepareMounts(sp); err != nil {
		return err
	}
	image, err := rt.imageReference(sp.Container)
	if err != nil {
		return err
	}
	envFile, cleanup, err := writeContainerEnv(s.paths, sp.Env)
	if err != nil {
		return err
	}
	defer cleanup()
	host, err := rt.host()
	if err != nil {
		return err
	}
	args := containerCreateArgs(s.paths, sp, image, envFile, rt.kind == "docker" && host.LogJSON, oldVolumes(sp, old))
	aside := sp.Name + containerOldSuffix
	if old != nil {
		if leftover, err := rt.inspect(aside); err == nil && ownsContainer(s.paths, sp.Name, leftover) {
			if _, err := rt.run(containerStartTimeout, "rm", "-f", leftover.ID); err != nil {
				return err
			}
		}
		if _, err := rt.run(containerQueryTimeout, "rename", old.ID, aside); err != nil {
			return err
		}
	}
	_, err = rt.run(containerStartTimeout, args...)
	if err == nil {
		if _, err = rt.run(containerStartTimeout, "start", sp.Name); err != nil {
			err = fmt.Errorf("启动容器失败: %w", err)
		}
	} else {
		err = fmt.Errorf("创建容器失败: %w", err)
	}
	if err != nil {
		if made, inspectErr := rt.inspect(sp.Name); inspectErr == nil && ownsContainer(s.paths, sp.Name, made) && (old == nil || made.ID != old.ID) {
			_, _ = rt.run(containerStartTimeout, "rm", "-f", made.ID)
		}
		if old != nil {
			if _, renameErr := rt.run(containerQueryTimeout, "rename", old.ID, sp.Name); renameErr != nil {
				log.Printf("恢复服务 %s 的原容器名失败: %v", sp.Name, renameErr)
			}
		}
		return err
	}
	if old != nil {
		s.mu.Lock()
		keep := s.keepOldContainer
		s.mu.Unlock()
		if !keep {
			// Volumes stay: the new container uses them.
			if _, err := rt.run(containerStartTimeout, "rm", old.ID); err != nil {
				log.Printf("删除服务 %s 的旧容器失败: %v", sp.Name, err)
			}
		}
	}
	return nil
}

// oldVolumes lists volumes to hand on to the successor. An image may declare
// data directories; if they are not mounted Docker creates an unnamed volume,
// and a new container would start with an empty one.
func oldVolumes(sp *ServiceSpec, old *containerInspect) []string {
	if old == nil {
		return nil
	}
	mounted := map[string]bool{}
	for _, value := range sp.Container.Mounts {
		if mount, err := spec.ParseMount(value); err == nil {
			mounted[path.Clean(mount.Target)] = true
		}
	}
	var volumes []string
	for _, mount := range old.Mounts {
		// Named ones were chosen in the configuration and have been taken out of it.
		if mount.Type == "volume" && unnamedVolume(mount.Name) && mount.Destination != "" && !mounted[path.Clean(mount.Destination)] {
			volumes = append(volumes, mount.Name+":"+mount.Destination)
		}
	}
	sort.Strings(volumes)
	return volumes
}

func unnamedVolume(name string) bool {
	if len(name) != 64 {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

func containerCreateArgs(paths Paths, sp *ServiceSpec, image, envFile string, rotateLogs bool, volumes []string) []string {
	c := sp.Container
	args := []string{"create", "--name", sp.Name, "--restart", "no",
		"--label", containerLabelService + "=" + sp.Name, "--label", containerLabelBase + "=" + paths.containerBase(),
		"--label", containerLabelConfig + "=" + containerConfigHash(sp),
		"--stop-timeout", strconv.Itoa(containerStopSeconds(c))}
	for _, port := range c.Ports {
		args = append(args, "-p", port)
	}
	for _, value := range c.Mounts {
		mount, err := spec.ParseMount(value)
		if err != nil {
			continue // validated before
		}
		source := mountSource(sp, mount)
		if mount.Mode != "" {
			mount.Mode = ":" + mount.Mode
		}
		args = append(args, "-v", source+":"+mount.Target+mount.Mode)
	}
	for _, volume := range volumes {
		args = append(args, "-v", volume)
	}
	for _, option := range [][2]string{{"--network", c.Network}, {"--memory", c.Memory}, {"--cpus", c.CPUs}, {"--entrypoint", c.Entrypoint}, {"--env-file", envFile}} {
		if option[1] != "" {
			args = append(args, option[0], option[1])
		}
	}
	// An env file has one line per variable.
	names := make([]string, 0, len(sp.Env))
	for name, value := range sp.Env {
		if strings.ContainsAny(value, "\r\n") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		args = append(args, "-e", name+"="+sp.Env[name])
	}
	for _, option := range c.Options {
		if strings.HasPrefix(option, "--log-") {
			rotateLogs = false
		}
	}
	if rotateLogs {
		// Docker keeps logs without limit by default.
		args = append(args, "--log-opt", "max-size=20m", "--log-opt", "max-file=3")
	}
	args = append(args, c.Options...)
	args = append(args, image)
	return append(args, c.Command...)
}

// writeContainerEnv keeps values out of the process list.
func writeContainerEnv(paths Paths, env map[string]string) (string, func(), error) {
	names := make([]string, 0, len(env))
	for name, value := range env {
		if !strings.ContainsAny(value, "\r\n") {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "", func() {}, nil
	}
	sort.Strings(names)
	dir := filepath.Join(paths.Base, "run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(dir, ".container-env-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.Remove(f.Name()) }
	for _, name := range names {
		fmt.Fprintf(f, "%s=%s\n", name, env[name])
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return f.Name(), cleanup, nil
}

func mountSource(sp *ServiceSpec, mount spec.MountMapping) string {
	if !mount.Volume && strings.HasPrefix(mount.Source, "./") {
		return filepath.Join(sp.WorkDir, filepath.FromSlash(mount.Source[2:]))
	}
	return mount.Source
}

// Docker would create a missing source as a directory, which then stands in the
// way of the file that was meant.
var mountFileExtensions = map[string]bool{".conf": true, ".cnf": true, ".cfg": true, ".ini": true, ".yml": true, ".yaml": true, ".json": true, ".xml": true,
	".properties": true, ".toml": true, ".env": true, ".sh": true, ".sql": true, ".crt": true, ".cer": true, ".pem": true, ".key": true, ".txt": true, ".jar": true, ".war": true, ".jks": true}

func prepareMounts(sp *ServiceSpec) error {
	for _, value := range sp.Container.Mounts {
		mount, err := spec.ParseMount(value)
		if err != nil {
			return err
		}
		if mount.Volume {
			continue
		}
		source := mountSource(sp, mount)
		if strings.HasPrefix(mount.Source, "./") {
			if sp.WorkDir == "" {
				return fmt.Errorf("目录挂载 %s 使用了相对路径，但服务没有目录", value)
			}
			if err := os.MkdirAll(sp.WorkDir, 0o755); err != nil {
				return err
			}
			// A link in the service directory must not lead out of it.
			resolved, err := resolveExistingPath(source)
			if err != nil {
				return err
			}
			if base, err := resolveExistingPath(sp.WorkDir); err != nil || !webPathContains(base, resolved) {
				return fmt.Errorf("目录挂载 %s 指向服务目录之外", value)
			}
		}
		if exists(source) {
			continue
		}
		if mountFileExtensions[strings.ToLower(filepath.Ext(source))] {
			hint := "请先在本机放好该文件"
			if strings.HasPrefix(mount.Source, "./") {
				hint = "请先在“文件”里上传到服务目录"
			}
			return fmt.Errorf("要挂载的文件 %s 不存在，%s", source, hint)
		}
		if err := os.MkdirAll(source, 0o755); err != nil {
			return fmt.Errorf("创建挂载目录 %s 失败: %w", source, err)
		}
	}
	return nil
}

func (s *Supervisor) monitorContainer(run *containerRun, sp *ServiceSpec, stopCh, detachCh chan struct{}) error {
	if sp.HealthCheck != nil {
		hcStop := make(chan struct{})
		defer close(hcStop)
		go s.healthLoop(sp.HealthCheck, hcStop)
	}
	ticker := time.NewTicker(containerTick)
	defer ticker.Stop()
	s.applyImageHealth(run, sp)
	inspected := time.Now()
	var unreachable time.Time
	for {
		select {
		case <-detachCh:
			return errSupervisorDetached
		case <-stopCh:
			return s.stopContainer(run, sp)
		case <-ticker.C:
		}
		visible, alive := run.process()
		interval := containerInspectFast
		if time.Since(run.startedAt) < containerInspectEarly {
			interval = 0 // the process may have ended before it was seen
		}
		if visible && alive {
			interval = containerInspectSlow
			if run.health != "" && sp.HealthCheck == nil {
				interval = containerInspectHealth
			}
		}
		if (alive || !visible) && time.Since(inspected) < interval {
			continue
		}
		info, err := run.runtime.inspect(run.id)
		inspected = time.Now()
		switch {
		case errors.Is(err, os.ErrNotExist):
			return s.finishContainer(run, errors.New("容器已被删除"))
		case err != nil:
			if alive {
				continue // Docker restarts without its containers (live-restore)
			}
			if unreachable.IsZero() {
				unreachable = time.Now()
			} else if time.Since(unreachable) > containerDaemonWait {
				return s.finishContainer(run, err)
			}
			continue
		}
		unreachable = time.Time{}
		if !info.State.Running {
			return s.finishContainer(run, s.containerExit(run.runtime, info, time.Since(run.startedAt)))
		}
		// Possibly restarted by hand.
		s.mu.Lock()
		run.update(info)
		s.startedAt = run.startedAt
		s.mu.Unlock()
		s.applyImageHealth(run, sp)
	}
}

// applyImageHealth shows the image's own health check unless the service has one.
func (s *Supervisor) applyImageHealth(run *containerRun, sp *ServiceSpec) {
	if sp.HealthCheck != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch run.health {
	case "healthy", "unhealthy":
		healthy := run.health == "healthy"
		s.healthy = &healthy
	default:
		s.healthy = nil
	}
}

func (s *Supervisor) stopContainer(run *containerRun, sp *ServiceSpec) error {
	seconds := containerStopSeconds(sp.Container)
	log.Printf("服务 %s 正在停止容器 %s", sp.Name, shortImageID(run.id))
	_, err := run.runtime.run(time.Duration(seconds)*time.Second+containerStopMargin, "stop", "-t", strconv.Itoa(seconds), run.id)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		if info, inspectErr := run.runtime.inspect(run.id); inspectErr != nil && !errors.Is(inspectErr, os.ErrNotExist) || inspectErr == nil && info.State.Running {
			_ = s.finishContainer(run, nil)
			return &containerStopError{err}
		}
	}
	return s.finishContainer(run, errors.New("容器已停止"))
}

const containerStopMargin = 30 * time.Second

func (s *Supervisor) finishContainer(run *containerRun, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handoff {
		return errSupervisorDetached
	}
	if time.Since(run.startedAt) > stableRunDuration {
		s.failures = 0
	}
	s.container = nil
	s.healthy = nil
	return cause
}

// containerExit says why a container ended, with its last words if it did so
// right after the start.
func (s *Supervisor) containerExit(rt *containerRuntime, info *containerInspect, ranFor time.Duration) error {
	text := fmt.Sprintf("容器退出，退出码 %d", info.State.ExitCode)
	switch {
	case info.State.OOMKilled:
		text = "容器超出内存上限被系统终止（OOM），退出码 " + strconv.Itoa(info.State.ExitCode)
	case info.State.Status == "created":
		text = "容器没有启动"
	}
	if info.State.Error != "" {
		text += "：" + rt.explain(info.State.Error).text
	}
	if ranFor > 0 {
		text += fmt.Sprintf(" (运行 %s)", ranFor.Round(time.Second))
	}
	// Not after a signal: then it had nothing to say about the end.
	if ranFor < time.Minute && info.State.ExitCode != 137 && info.State.ExitCode != 143 {
		if lines, err := rt.logs(info.ID, 5); err == nil {
			for i := len(lines) - 1; i >= 0; i-- {
				if line := strings.TrimSpace(lines[i]); line != "" {
					if len(line) > 300 {
						line = strings.ToValidUTF8(line[:300], "") + "…"
					}
					text += "；最后一行日志：" + line
					break
				}
			}
		}
	}
	return errors.New(text)
}

// logs returns the last lines of both output streams.
func (r *containerRuntime) logs(id string, lines int) ([]string, error) {
	if lines <= 0 {
		lines = 200
	}
	out, err := r.runCombined(containerQueryTimeout*2, "logs", "--tail", strconv.Itoa(lines), id)
	if err != nil {
		return nil, err
	}
	out = strings.TrimSuffix(ansiSequenceRe.ReplaceAllString(out, ""), "\n")
	if out == "" {
		return []string{}, nil
	}
	list := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	if len(list) > lines {
		list = list[len(list)-lines:]
	}
	return list, nil
}

// adoptContainer resumes supervising a container that runs although the service
// counts as stopped: found after an Agent start, or started by hand.
func (s *Supervisor) adoptContainer() {
	if !s.opMu.TryLock() {
		return // being started or stopped
	}
	defer s.opMu.Unlock()
	s.mu.Lock()
	sp, busy := s.spec, s.desired || s.handoff || s.deploying || s.blockedErr != nil || s.record != nil
	done := s.done
	s.mu.Unlock()
	if busy || sp.Container == nil {
		return
	}
	if done != nil {
		select {
		case <-done:
		default:
			return
		}
	}
	rt, err := findContainerRuntime(sp.Container.Runtime)
	if err != nil {
		return
	}
	info, err := rt.inspect(sp.Name)
	if err != nil || !info.State.Running || !ownsContainer(s.paths, sp.Name, info) {
		return
	}
	run := newContainerRun(rt, info)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.desired || s.handoff || s.deploying {
		return
	}
	s.container, s.startedAt, s.state, s.lastErr = run, run.startedAt, StateRunning, ""
	s.desired, s.failures, s.healthy = true, 0, nil
	s.stopCh, s.done, s.detachCh = make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	log.Printf("服务 %s 的容器 %s 正在运行，恢复监管", sp.Name, shortImageID(run.id))
	go s.loop(s.stopCh, s.detachCh, s.done, nil)
}

// releaseContainer ends supervision and leaves the container running.
func (s *Supervisor) releaseContainer() {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	done, supervised := s.done, s.desired && s.detachCh != nil && !s.handoff
	s.handoff = true
	if supervised {
		close(s.detachCh)
	}
	s.mu.Unlock()
	if supervised && done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *Supervisor) isContainer() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spec.Container != nil
}

// containerStatusLocked describes the container for the service list.
func (s *Supervisor) containerStatusLocked() *proto.ContainerStatus {
	c := s.spec.Container
	if c == nil {
		return nil
	}
	status := &proto.ContainerStatus{Runtime: c.Runtime, Image: c.Image, Ports: c.Ports, Network: c.Network}
	if s.container != nil {
		status.ID = shortImageID(s.container.id)
	}
	return status
}

// reconcileContainers looks for containers that run unsupervised.
func (m *Manager) reconcileContainers() {
	m.mu.Lock()
	idle := map[string][]*Supervisor{} // runtime -> services
	if !m.upgrading && m.recoveryErr == nil {
		for _, s := range m.sups {
			s.mu.Lock()
			if c := s.spec.Container; c != nil && !s.desired && !s.handoff && !s.deploying {
				idle[c.Runtime] = append(idle[c.Runtime], s)
			}
			s.mu.Unlock()
		}
	}
	m.mu.Unlock()
	for kind, sups := range idle {
		rt, err := findContainerRuntime(kind)
		if err != nil {
			continue
		}
		// One call for all of them.
		out, err := rt.run(containerQueryTimeout, "ps", "--no-trunc", "--filter", "label="+containerLabelBase+"="+m.paths.containerBase(), "--format", "{{.Names}}")
		if err != nil {
			continue
		}
		running := map[string]bool{}
		for _, name := range strings.Fields(out) {
			running[name] = true
		}
		for _, s := range sups {
			if running[s.Spec().Name] {
				s.adoptContainer()
			}
		}
	}
}

// RunContainerReconcile repeats it until stop is closed.
func (m *Manager) RunContainerReconcile(stop chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		m.reconcileContainers()
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

// containerLogs shows the container's own output; before there is a container,
// the notes of what the Agent did.
func (c *Connector) containerLogs(sup *Supervisor, lines int) ([]string, error) {
	sp := sup.Spec()
	rt, err := findContainerRuntime(sp.Container.Runtime)
	if err != nil {
		return nil, err
	}
	info, err := rt.inspect(sp.Name)
	if err == nil && !ownsContainer(c.paths, sp.Name, info) || errors.Is(err, os.ErrNotExist) {
		notes, err := logfile.ReadLastLines(c.paths.ServiceLog(sp.Name), lines)
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return notes, err
	}
	if err != nil {
		return nil, err
	}
	return rt.logs(info.ID, lines)
}
