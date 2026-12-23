package agent

import (
	"errors"
	"fmt"
	"jarpilot/internal/proto"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// State and Status are part of the control protocol; see proto.ServiceStatus.
type State = proto.ServiceState

const (
	StateStopped  = proto.StateStopped
	StateStarting = proto.StateStarting
	StateRunning  = proto.StateRunning
	StateBackoff  = proto.StateBackoff
	StateFailed   = proto.StateFailed
)

const (
	stopGracePeriod   = 15 * time.Second
	stableRunDuration = 5 * time.Minute
	maxBackoff        = 60 * time.Second
	healthInterval    = 15 * time.Second
	maxLogSize        = 50 << 20
)

type Status = proto.ServiceStatus

type Supervisor struct {
	opMu  sync.Mutex
	mu    sync.Mutex
	spec  *ServiceSpec
	cfg   *AgentConfig
	paths Paths

	state     State
	cmd       *exec.Cmd
	startedAt time.Time
	restarts  int
	failures  int
	lastErr   string
	healthy   *bool

	desired            bool
	stopCh             chan struct{}
	done               chan struct{}
	detachCh           chan struct{}
	handoff            bool
	record             *processRecord
	waitDone           <-chan error
	blockedErr         error
	container          *containerRun // of a container service, while it runs
	keepOldContainer   bool          // an image update may still go back to it
	stopErr            error
	deploying          bool
	cpuSamplePID       int
	cpuSampleStartedAt time.Time
	cpuSampleAt        time.Time
	cpuSampleTotal     time.Duration
	cpuPercent         *float64

	// fileTimesMu guards the frontend directory scans behind the reported
	// last-update times; it is never held together with mu.
	fileTimesMu  sync.Mutex
	fileTimesGen uint64
	webTimes     map[string]webTimeCache
}

var errSupervisorDetached = errors.New("supervision handed off")

func NewSupervisor(spec *ServiceSpec, cfg *AgentConfig, paths Paths) *Supervisor {
	return &Supervisor{spec: spec, cfg: cfg, paths: paths, state: StateStopped}
}

func (s *Supervisor) Spec() *ServiceSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spec
}

// SetSpec 更新定义；运行中的进程不受影响，下次(重)启动时生效
func (s *Supervisor) SetSpec(spec *ServiceSpec) {
	s.mu.Lock()
	s.spec = spec
	s.mu.Unlock()
	s.InvalidateFileTimes()
}

func (s *Supervisor) Status() Status {
	s.mu.Lock()
	st := Status{
		Name:         s.spec.Name,
		Kind:         s.spec.Kind,
		NacosMajor:   s.spec.NacosMajor,
		Label:        s.spec.Label,
		State:        s.state,
		Restarts:     s.restarts,
		Healthy:      s.healthy,
		LastError:    s.lastErr,
		AutoStart:    s.spec.AutoStart,
		Jar:          s.spec.JarPath,
		WebDirs:      s.spec.WebDirs,
		FrontendOnly: s.spec.FrontendOnly,
		WebDirNotes:  s.spec.WebDirNotes,
		Container:    s.containerStatusLocked(),
	}
	if s.spec.HealthCheck != nil {
		st.HealthTarget = s.spec.HealthCheck.Target
	}
	if s.cmd != nil && s.cmd.Process != nil && s.record != nil {
		st.PID = s.cmd.Process.Pid
		st.StartedAt = s.startedAt
		st.UptimeSec = int64(time.Since(s.startedAt).Seconds())
	}
	if s.container != nil {
		st.StartedAt = s.startedAt
		st.UptimeSec = int64(time.Since(s.startedAt).Seconds())
		if s.container.identity != "" {
			st.PID = s.container.pid
		}
	}
	inContainer := s.container != nil
	fileTimes := s.fileTimesSnapshotLocked()
	s.mu.Unlock()
	// 前后端最后更新时间读磁盘，放到锁外
	s.fillUpdateTimes(&st, fileTimes)
	// 进程内存采集放到锁外（darwin 走 exec，不能占着 supervisor 锁）
	if st.PID > 0 && inContainer {
		st.MemRSS = containerMemory(st.PID)
		st.CPUPercent = s.sampleCPU(st.PID, st.StartedAt, containerCPUTime)
	} else if st.PID > 0 {
		st.MemRSS = procRSS(st.PID)
		st.CPUPercent = s.sampleCPU(st.PID, st.StartedAt, procCPUTime)
	}
	return st
}

func (s *Supervisor) sampleCPU(pid int, startedAt time.Time, cpuTime func(int) (time.Duration, bool)) *float64 {
	total, ok := cpuTime(pid)
	if !ok {
		return nil
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cpuSamplePID != pid || !s.cpuSampleStartedAt.Equal(startedAt) {
		s.cpuSamplePID, s.cpuSampleStartedAt = pid, startedAt
		s.cpuSampleAt, s.cpuSampleTotal, s.cpuPercent = now, total, nil
		return nil
	}
	seconds := now.Sub(s.cpuSampleAt).Seconds()
	if seconds >= .8 {
		if total >= s.cpuSampleTotal {
			value := float64(total-s.cpuSampleTotal) / float64(time.Second) / seconds * 100
			s.cpuPercent = &value
		} else {
			s.cpuPercent = nil
		}
		s.cpuSampleAt, s.cpuSampleTotal = now, total
	}
	if s.cpuPercent == nil {
		return nil
	}
	value := *s.cpuPercent
	return &value
}

func (s *Supervisor) startState() (State, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, s.lastErr, s.desired
}

func (s *Supervisor) Start() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.isDeploying() {
		return fmt.Errorf("服务 %s 正在发布，请等待完成", s.Spec().Name)
	}
	return s.start()
}

func (s *Supervisor) isDeploying() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deploying
}

func (s *Supervisor) beginDeployment() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deploying {
		return fmt.Errorf("服务 %s 正在发布", s.spec.Name)
	}
	s.deploying = true
	return nil
}

func (s *Supervisor) endDeployment() {
	s.mu.Lock()
	s.deploying = false
	s.mu.Unlock()
}

func (s *Supervisor) deploymentStart() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.start()
}

func (s *Supervisor) deploymentStop() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.stop()
}

func (s *Supervisor) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.spec.FrontendOnly {
		return fmt.Errorf("纯前端站点没有需要启动的进程")
	}
	if s.handoff {
		return fmt.Errorf("Agent 正在升级，服务操作已暂停")
	}
	if s.blockedErr != nil {
		return s.blockedErr
	}
	if s.desired {
		return nil
	}
	if s.spec.JarPath != "" && len(s.spec.Exec) == 0 {
		preflight, err := CheckJarCompatibility(s.spec, s.cfg, s.spec.JarPath)
		if err != nil {
			return fmt.Errorf("JAR/JDK 预检失败: %w", err)
		}
		if err := preflight.CompatibilityError(); err != nil {
			return err
		}
	}
	if s.spec.Container == nil {
		if err := s.checkBeforeStartLocked(); err != nil {
			return err
		}
	}
	s.stopErr = nil
	s.desired = true
	s.failures = 0
	s.lastErr = ""
	s.state = StateStarting
	s.stopCh = make(chan struct{}, 1)
	s.done = make(chan struct{})
	s.detachCh = make(chan struct{})
	log.Printf("服务 %s 请求启动", s.spec.Name)
	go s.loop(s.stopCh, s.detachCh, s.done, nil)
	return nil
}

func (s *Supervisor) Stop() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.isDeploying() {
		return fmt.Errorf("服务 %s 正在发布，请等待完成", s.Spec().Name)
	}
	return s.stop()
}

func (s *Supervisor) stop() error {
	s.mu.Lock()
	if s.handoff {
		s.mu.Unlock()
		return fmt.Errorf("Agent 正在升级，服务操作已暂停")
	}
	if s.blockedErr != nil {
		err := s.blockedErr
		s.mu.Unlock()
		return err
	}
	wasDesired := s.desired
	s.desired = false
	stopCh := s.stopCh
	done := s.done
	if s.state == StateFailed {
		s.state = StateStopped
	}
	limit := stopGracePeriod + 15*time.Second
	if c := s.spec.Container; c != nil {
		limit = time.Duration(containerStopSeconds(c))*time.Second + containerStopMargin + 30*time.Second
	}
	s.mu.Unlock()
	if !wasDesired && done == nil {
		return nil
	}
	if wasDesired {
		log.Printf("服务 %s 收到停止请求", s.Spec().Name)
	}
	select {
	case stopCh <- struct{}{}:
	default:
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(limit):
			return fmt.Errorf("等待 %s 停止超时", s.Spec().Name)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blockedErr != nil {
		return s.blockedErr
	}
	err := s.stopErr
	s.stopErr = nil
	return err
}

func (s *Supervisor) Restart() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.isDeploying() {
		return fmt.Errorf("服务 %s 正在发布，请等待完成", s.Spec().Name)
	}
	log.Printf("服务 %s 收到重启请求", s.Spec().Name)
	if err := s.stop(); err != nil {
		return err
	}
	return s.start()
}

func (s *Supervisor) loop(stopCh, detachCh chan struct{}, done chan struct{}, firstErr error) {
	defer close(done)
	waits := 0 // in a row, for Docker itself
	for i := 0; ; i++ {
		if i > 0 {
			s.mu.Lock()
			s.restarts++
			s.mu.Unlock()
		}
		err := firstErr
		firstErr = nil
		if err == nil {
			err = s.runOnce(stopCh, detachCh)
		}
		s.mu.Lock()
		if errors.Is(err, errSupervisorDetached) || s.handoff {
			s.mu.Unlock()
			return
		}
		if s.blockedErr != nil {
			s.state = StateFailed
			s.desired = false
			s.lastErr = s.blockedErr.Error()
			s.mu.Unlock()
			return
		}
		var stopFailed *containerStopError
		if errors.As(err, &stopFailed) {
			s.state, s.desired = StateFailed, false
			s.lastErr, s.stopErr = err.Error(), err
			s.mu.Unlock()
			return
		}
		if !s.desired {
			s.state = StateStopped
			name := s.spec.Name
			s.mu.Unlock()
			log.Printf("服务 %s 已停止", name)
			return
		}
		if err == nil {
			err = errors.New("进程已退出")
		}
		reason := err.Error()
		s.lastErr = reason
		name := s.spec.Name
		// After a boot Docker may come up later than the Agent: that is no
		// failure of the service.
		unavailable := errors.Is(err, errContainerUnavailable)
		if unavailable {
			waits++
		} else {
			waits = 0
			s.failures++
		}
		pol := s.spec.Restart
		if !pol.Enabled || (!unavailable && pol.MaxRetries > 0 && s.failures > pol.MaxRetries) {
			s.state = StateFailed
			s.desired = false
			s.mu.Unlock()
			log.Printf("服务 %s 已失败，停止自动重试: %s", name, reason)
			s.noteServiceLog(name, reason+"；已停止自动重试")
			return
		}
		delay := backoffDelay(pol.BackoffSeconds, s.failures+waits)
		s.state = StateBackoff
		s.mu.Unlock()
		log.Printf("服务 %s 进程退出或启动失败: %s；%s 后重试", name, reason, delay)
		s.noteServiceLog(name, fmt.Sprintf("%s；%s 后重试", reason, delay))
		select {
		case <-detachCh:
			return
		case <-stopCh:
			s.mu.Lock()
			s.state = StateStopped
			s.mu.Unlock()
			return
		case <-time.After(delay):
		}
	}
}

// noteServiceLog records why a process ended next to its own output: a program
// that cannot be executed, or dies from a signal, prints nothing itself.
func (s *Supervisor) noteServiceLog(name, text string) {
	f, err := openServiceLog(s.paths, name)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "--- jarpilot: %s ---\n", text)
}

func describeStartError(program string, err error) error {
	switch {
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("启动失败: %w（程序没有执行权限，请在本机执行 chmod +x %s；若已有权限，检查所在磁盘是否以 noexec 挂载）", err, program)
	case errors.Is(err, syscall.ENOEXEC):
		return fmt.Errorf("启动失败: %w（程序与本机的系统或 CPU 不匹配，或文件不完整）", err)
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("启动失败: %w（程序文件不存在，或缺少它需要的动态加载器）", err)
	}
	return fmt.Errorf("启动失败: %w", err)
}

func backoffDelay(baseSeconds, failures int) time.Duration {
	if baseSeconds <= 0 {
		baseSeconds = 3
	}
	d := time.Duration(baseSeconds) * time.Second
	for i := 1; i < failures; i++ {
		d *= 2
		if d >= maxBackoff {
			return maxBackoff
		}
	}
	return d
}

func (s *Supervisor) runOnce(stopCh, detachCh chan struct{}) error {
	s.mu.Lock()
	if s.record == nil && (s.container != nil || s.spec.Container != nil) {
		s.mu.Unlock()
		return s.runContainer(stopCh, detachCh)
	}
	if s.record != nil && s.cmd != nil {
		s.mu.Unlock()
		return s.monitorProcess(stopCh, detachCh)
	}
	spec := s.spec
	cfg := s.cfg
	s.state = StateStarting
	s.healthy = nil
	s.mu.Unlock()

	logF, err := openServiceLog(s.paths, spec.Name)
	if err != nil {
		return err
	}
	defer logF.Close()

	machineEnv, err := readMachineEnv(s.paths)
	if err != nil {
		return fmt.Errorf("读取机器环境变量失败: %w", err)
	}
	effectiveCfg := *cfg
	if spec.JavaHome == "" && effectiveCfg.JavaHome == "" && machineEnv.Values["JAVA_HOME"] != "" {
		effectiveCfg.JavaHome = machineEnv.Values["JAVA_HOME"]
	}
	cmd, err := buildCommand(spec, &effectiveCfg)
	if err != nil {
		return err
	}
	cmd.Env = serviceEnvironment(machineEnv.Values, spec.Env)
	cmd.Stdout = logF
	cmd.Stderr = logF
	applySysProcAttr(cmd)

	fmt.Fprintf(logF, "\n--- jarpilot: starting %s at %s ---\n", spec.Name, time.Now().Format(time.RFC3339))
	if err := cmd.Start(); err != nil {
		return describeStartError(cmd.Path, err)
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	identity, err := processIdentity(cmd.Process.Pid)
	if err != nil {
		if !os.IsNotExist(err) {
			_ = cmd.Process.Kill()
		}
		<-waitDone
		return fmt.Errorf("无法记录新进程身份: %w", err)
	}
	startedAt := time.Now()

	s.mu.Lock()
	record := &processRecord{Version: 1, Name: spec.Name, PID: cmd.Process.Pid, Identity: identity, StartedAt: startedAt, Restarts: s.restarts}
	if err := writeProcessRecord(s.paths, record); err != nil {
		s.mu.Unlock()
		_ = cmd.Process.Kill()
		<-waitDone
		return fmt.Errorf("保存进程身份失败: %w", err)
	}
	s.cmd = cmd
	s.record = record
	s.waitDone = waitDone
	s.startedAt = startedAt
	s.state = StateRunning
	s.mu.Unlock()
	log.Printf("服务 %s 进程已启动 PID %d", spec.Name, record.PID)
	return s.monitorProcess(stopCh, detachCh)
}

func (s *Supervisor) monitorProcess(stopCh, detachCh chan struct{}) error {
	s.mu.Lock()
	spec, record, waitDone := s.spec, *s.record, s.waitDone
	s.mu.Unlock()
	var hcStop chan struct{}
	if spec.HealthCheck != nil {
		hcStop = make(chan struct{})
		go s.healthLoop(spec.HealthCheck, hcStop)
	}
	stopHC := func() {
		if hcStop != nil {
			close(hcStop)
			hcStop = nil
		}
	}
	defer stopHC()

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-detachCh:
			return errSupervisorDetached
		case <-stopCh:
			log.Printf("服务 %s 正在停止 PID %d", record.Name, record.PID)
			if err := s.stopRecordedProcess(record); err != nil {
				s.blockProcess(err)
				return err
			}
			return s.finishRecordedProcess(record, nil)
		case werr := <-waitDone:
			return s.finishRecordedProcess(record, werr)
		case <-ticker.C:
			identity, err := processIdentity(record.PID)
			if os.IsNotExist(err) {
				return s.finishRecordedProcess(record, fmt.Errorf("进程已退出"))
			}
			if err != nil || identity != record.Identity {
				if err == nil {
					err = fmt.Errorf("PID %d 的进程身份已改变", record.PID)
				}
				s.blockProcess(err)
				return err
			}
		}
	}
}

func (s *Supervisor) clearCmd() {
	s.mu.Lock()
	s.cmd = nil
	s.record = nil
	s.waitDone = nil
	s.mu.Unlock()
}

func (s *Supervisor) healthLoop(hc *HealthCheck, stop chan struct{}) {
	grace := time.Duration(hc.StartupGraceSeconds) * time.Second
	if grace <= 0 {
		grace = 10 * time.Second
	}
	select {
	case <-stop:
		return
	case <-time.After(grace):
	}
	ticker := time.NewTicker(healthInterval)
	defer ticker.Stop()
	fails := 0
	for {
		ok := checkHealth(hc)
		select {
		case <-stop:
			return
		default:
		}
		s.mu.Lock()
		if s.handoff {
			s.mu.Unlock()
			return
		}
		h := ok
		s.healthy = &h
		name := s.spec.Name
		deploying := s.deploying
		s.mu.Unlock()
		if ok {
			fails = 0
		} else {
			fails++
			if !deploying && hc.RestartAfterFails > 0 && fails >= hc.RestartAfterFails {
				log.Printf("服务 %s 健康检查连续 %d 次失败，触发自动重启", name, fails)
				s.opMu.Lock()
				if s.isDeploying() {
					s.opMu.Unlock()
					fails = 0
					continue
				}
				select {
				case <-stop:
				default:
					if err := s.stop(); err == nil {
						_ = s.start()
					}
				}
				s.opMu.Unlock()
				return
			}
		}
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

func checkHealth(hc *HealthCheck) bool {
	timeout := time.Duration(hc.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	switch hc.Type {
	case "http":
		client := &http.Client{Timeout: timeout}
		resp, err := client.Get(hc.Target)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode >= 200 && resp.StatusCode < 400
	default:
		target := hc.Target
		if !strings.Contains(target, ":") {
			target = "127.0.0.1:" + target
		}
		conn, err := net.DialTimeout("tcp", target, timeout)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}
}

func buildCommand(spec *ServiceSpec, cfg *AgentConfig) (*exec.Cmd, error) {
	var cmd *exec.Cmd
	if len(spec.Exec) > 0 {
		cmd = exec.Command(spec.Exec[0], spec.Exec[1:]...)
	} else {
		args := append([]string{}, spec.JvmOpts...)
		if spec.Kind == "nacos" {
			mode, err := nacosDefaultMode(spec)
			if err != nil {
				return nil, err
			}
			filtered := args[:0]
			for _, option := range args {
				if option != "-Dnacos.standalone=true" {
					filtered = append(filtered, option)
				}
			}
			args = filtered
			if mode == "standalone" {
				args = append(args, "-Dnacos.standalone=true")
			}
		}
		args = append(args, "-jar", spec.JarPath)
		args = append(args, spec.Args...)
		cmd = exec.Command(ResolveJava(spec, cfg), args...)
	}
	if spec.WorkDir != "" {
		cmd.Dir = spec.WorkDir
	} else if spec.JarPath != "" {
		cmd.Dir = filepath.Dir(spec.JarPath)
	}
	env := os.Environ()
	for k, v := range spec.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	return cmd, nil
}

func openServiceLog(p Paths, name string) (*os.File, error) {
	path := p.ServiceLog(name)
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLogSize {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}
