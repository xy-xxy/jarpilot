package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

type processRecord struct {
	Version   int       `json:"version"`
	Name      string    `json:"name"`
	PID       int       `json:"pid"`
	Identity  string    `json:"identity"`
	StartedAt time.Time `json:"started_at"`
	Restarts  int       `json:"restarts"`
	External  bool      `json:"external,omitempty"`
}

type handoffService struct {
	State  State          `json:"state"`
	Record *processRecord `json:"process,omitempty"`
}

type handoffManifest struct {
	Version    int                       `json:"version"`
	Services   map[string]handoffService `json:"services"`
	DailyFired map[string]string         `json:"daily_fired,omitempty"`
}

func processRecordPath(paths Paths, name string) string {
	return filepath.Join(paths.Base, "run", name+".json")
}
func handoffManifestPath(paths Paths) string {
	return filepath.Join(paths.Base, "run", ".agent-handoff.json")
}

func writePrivateRuntimeFile(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".process-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func validateProcessRecord(record *processRecord, name string) error {
	if record == nil || record.Version != 1 || record.Name != name || !nameRe.MatchString(name) || record.PID <= 0 || record.Identity == "" || record.StartedAt.IsZero() || record.Restarts < 0 {
		return fmt.Errorf("服务 %s 的进程记录无效，拒绝重复启动", name)
	}
	return nil
}

func readProcessRecord(paths Paths, name string) (*processRecord, error) {
	data, err := os.ReadFile(processRecordPath(paths, name))
	if err != nil {
		return nil, err
	}
	var record processRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("服务 %s 的进程记录损坏: %w", name, err)
	}
	if err := validateProcessRecord(&record, name); err != nil {
		return nil, err
	}
	return &record, nil
}

func writeProcessRecord(paths Paths, record *processRecord) error {
	if err := validateProcessRecord(record, record.Name); err != nil {
		return err
	}
	return writePrivateRuntimeFile(processRecordPath(paths, record.Name), record)
}

func matchingProcess(record *processRecord) (bool, error) {
	identity, err := processIdentity(record.PID)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("无法确认服务 %s 进程身份: %w", record.Name, err)
	}
	if identity != record.Identity {
		return false, fmt.Errorf("服务 %s 的 PID %d 已被其它进程占用，拒绝接管或重复启动", record.Name, record.PID)
	}
	return true, nil
}

func (s *Supervisor) checkBeforeStartLocked() error {
	record, err := readProcessRecord(s.paths, s.spec.Name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	alive, err := matchingProcess(record)
	if err != nil {
		return err
	}
	if alive {
		return fmt.Errorf("服务 %s 已有存活进程 %d，请先恢复监管", record.Name, record.PID)
	}
	return os.Remove(processRecordPath(s.paths, record.Name))
}

func (s *Supervisor) blockProcess(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blockedErr = err
	s.lastErr = err.Error()
}

func (s *Supervisor) finishRecordedProcess(record processRecord, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handoff {
		return errSupervisorDetached
	}
	current, err := readProcessRecord(s.paths, record.Name)
	if err != nil && !os.IsNotExist(err) {
		s.blockedErr = err
		return err
	}
	if err == nil && (current.PID != record.PID || current.Identity != record.Identity) {
		s.blockedErr = fmt.Errorf("服务 %s 的进程记录已变更，停止自动操作", record.Name)
		return s.blockedErr
	}
	if err := os.Remove(processRecordPath(s.paths, record.Name)); err != nil && !os.IsNotExist(err) {
		s.blockedErr = err
		return err
	}
	ranFor := time.Since(s.startedAt)
	if ranFor > stableRunDuration {
		s.failures = 0
	}
	if s.waitDone == nil && s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Release()
	}
	s.cmd = nil
	s.record = nil
	s.waitDone = nil
	s.healthy = nil
	if cause != nil {
		return fmt.Errorf("进程退出: %v (运行 %s)", cause, ranFor.Round(time.Second))
	}
	return fmt.Errorf("进程退出，退出码 0 (运行 %s)", ranFor.Round(time.Second))
}

func (s *Supervisor) stopRecordedProcess(record processRecord) error {
	alive, err := matchingProcess(&record)
	if err != nil || !alive {
		return err
	}
	process, err := os.FindProcess(record.PID)
	if err != nil {
		return err
	}
	defer process.Release()
	cmd := &exec.Cmd{Process: process}
	if record.External {
		if runtime.GOOS == "windows" {
			err = process.Kill()
		} else {
			err = process.Signal(syscall.SIGTERM)
		}
		if err != nil {
			if alive, checkErr := matchingProcess(&record); checkErr != nil {
				return checkErr
			} else if alive {
				return err
			}
		}
	} else {
		gracefulStop(cmd)
	}
	deadline := time.Now().Add(stopGracePeriod)
	forced := false
	for {
		alive, err := matchingProcess(&record)
		if err != nil || !alive {
			return err
		}
		if time.Now().After(deadline) {
			if forced {
				return fmt.Errorf("等待服务 %s 进程退出超时", record.Name)
			}
			if record.External {
				err = process.Kill()
			} else {
				err = killTree(cmd)
			}
			if err != nil {
				return err
			}
			forced = true
			deadline = time.Now().Add(5 * time.Second)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// AdoptProcess takes over monitoring without starting a replacement or changing
// inherited log descriptors. External processes never inherit our group-kill rule.
func (s *Supervisor) AdoptProcess(pid int, identity string, startedAt time.Time, external bool) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handoff {
		return fmt.Errorf("Agent 正在升级，不能接管进程")
	}
	if s.desired || s.record != nil {
		return fmt.Errorf("服务已有进程监管")
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	record := &processRecord{Version: 1, Name: s.spec.Name, PID: pid, Identity: identity, StartedAt: startedAt, External: external}
	if err := validateProcessRecord(record, s.spec.Name); err != nil {
		return err
	}
	alive, err := matchingProcess(record)
	if err != nil {
		return err
	}
	if !alive {
		return fmt.Errorf("待接管进程已退出")
	}
	if _, err := os.Lstat(processRecordPath(s.paths, s.spec.Name)); !os.IsNotExist(err) {
		return fmt.Errorf("服务进程记录已存在或无法访问")
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := writeProcessRecord(s.paths, record); err != nil {
		_ = process.Release()
		return err
	}
	s.attachRecordLocked(record, process, nil)
	return nil
}

func (s *Supervisor) attachRecordLocked(record *processRecord, process *os.Process, firstErr error) {
	s.startedAt = record.StartedAt
	s.restarts = record.Restarts
	s.desired = true
	s.blockedErr = nil
	s.lastErr = ""
	s.healthy = nil
	if process != nil {
		copy := *record
		s.record = &copy
		s.cmd = &exec.Cmd{Process: process}
		s.state = StateRunning
	} else {
		s.state = StateBackoff
	}
	s.waitDone = nil
	s.stopCh = make(chan struct{}, 1)
	s.detachCh = make(chan struct{})
	s.done = make(chan struct{})
	go s.loop(s.stopCh, s.detachCh, s.done, firstErr)
}

func (m *Manager) UpgradeInProgress() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.upgrading || m.upgradePending
}

func (m *Manager) BeginUpgradePending() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading || m.upgradePending {
		return fmt.Errorf("Agent 升级正在进行中")
	}
	m.upgradePending = true
	return nil
}

func (m *Manager) EndUpgradePending() { m.mu.Lock(); m.upgradePending = false; m.mu.Unlock() }

func (m *Manager) orderedSupervisorsLocked() []*Supervisor {
	sups := make([]*Supervisor, 0, len(m.sups))
	names := make([]string, 0, len(m.sups))
	for name := range m.sups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sups = append(sups, m.sups[name])
	}
	return sups
}

func (m *Manager) PrepareUpgrade() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if m.upgrading {
		m.mu.Unlock()
		return fmt.Errorf("Agent 已在准备升级")
	}
	m.upgrading = true
	sups := m.orderedSupervisorsLocked()
	dailyFired := map[string]string{}
	for name, stamp := range m.dailyFired {
		dailyFired[name] = stamp
	}
	m.mu.Unlock()
	for _, s := range sups {
		s.opMu.Lock()
	}
	for _, s := range sups {
		s.mu.Lock()
	}
	manifest := handoffManifest{Version: 1, Services: map[string]handoffService{}, DailyFired: dailyFired}
	containers := containerHandoff{Version: 1, States: map[string]State{}, DailyFired: map[string]string{}}
	var prepErr error
	for _, s := range sups {
		if s.blockedErr != nil {
			prepErr = s.blockedErr
			break
		}
		entry := handoffService{State: s.state}
		switch s.state {
		case StateRunning:
			if s.spec.Container != nil {
				if !s.desired || s.container == nil || s.detachCh == nil {
					prepErr = fmt.Errorf("服务 %s 状态正在变化，请稍后重试", s.spec.Name)
				}
				break
			}
			if !s.desired || s.record == nil || s.detachCh == nil {
				prepErr = fmt.Errorf("服务 %s 状态正在变化，请稍后重试", s.spec.Name)
				break
			}
			alive, err := matchingProcess(s.record)
			if err != nil {
				prepErr = err
				break
			}
			if !alive {
				prepErr = fmt.Errorf("服务 %s 已退出，请等待监管完成", s.spec.Name)
				break
			}
			copy := *s.record
			entry.Record = &copy
		case StateStopped, StateFailed:
			if s.desired || s.record != nil {
				prepErr = fmt.Errorf("服务 %s 尚未完全停止", s.spec.Name)
			}
		default:
			prepErr = fmt.Errorf("服务 %s 处于 %s，请等待稳定后升级", s.spec.Name, s.state)
		}
		if prepErr != nil {
			break
		}
		if s.spec.Container != nil {
			// Kept apart: an older Agent refuses a manifest naming services it
			// does not know, and must still be able to take back over.
			containers.States[s.spec.Name] = s.state
			if stamp, ok := manifest.DailyFired[s.spec.Name]; ok {
				containers.DailyFired[s.spec.Name] = stamp
				delete(manifest.DailyFired, s.spec.Name)
			}
			continue
		}
		manifest.Services[s.spec.Name] = entry
	}
	if prepErr == nil && len(containers.States) > 0 {
		prepErr = writePrivateRuntimeFile(containerHandoffPath(m.paths), &containers)
	}
	if prepErr == nil {
		prepErr = writePrivateRuntimeFile(handoffManifestPath(m.paths), &manifest)
	}
	if prepErr == nil {
		for _, s := range sups {
			s.handoff = true
			if s.state == StateRunning {
				close(s.detachCh)
			}
		}
	}
	for i := len(sups) - 1; i >= 0; i-- {
		sups[i].mu.Unlock()
		sups[i].opMu.Unlock()
	}
	if prepErr != nil {
		m.mu.Lock()
		m.upgrading = false
		m.mu.Unlock()
		return prepErr
	}
	for _, s := range sups {
		s.mu.Lock()
		done := s.done
		running := s.state == StateRunning
		s.mu.Unlock()
		if running && done != nil {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				return fmt.Errorf("等待服务 %s 暂停监管超时", s.Spec().Name)
			}
		}
	}
	return nil
}

func (m *Manager) AbortUpgrade() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if !m.upgrading {
		m.mu.Unlock()
		return nil
	}
	sups := m.orderedSupervisorsLocked()
	m.mu.Unlock()
	for _, s := range sups {
		s.mu.Lock()
		done := s.done
		running := s.record != nil || s.container != nil
		s.mu.Unlock()
		if running && done != nil {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				return fmt.Errorf("服务 %s 仍未暂停，暂不能恢复监管", s.Spec().Name)
			}
		}
	}
	if err := os.Remove(handoffManifestPath(m.paths)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(containerHandoffPath(m.paths))
	for _, s := range sups {
		s.opMu.Lock()
		s.mu.Lock()
		s.handoff = false
		if s.record != nil || s.container != nil {
			s.detachCh = make(chan struct{})
			s.done = make(chan struct{})
			go s.loop(s.stopCh, s.detachCh, s.done, nil)
		}
		s.mu.Unlock()
		s.opMu.Unlock()
	}
	m.mu.Lock()
	m.upgrading = false
	m.mu.Unlock()
	return nil
}

func (m *Manager) RecoverProcesses() (recoverErr error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading {
		return fmt.Errorf("正在交接进程，不能同时恢复")
	}
	defer func() {
		m.recoveryErr = recoverErr
		if recoverErr != nil {
			for _, s := range m.sups {
				s.mu.Lock()
				s.blockedErr = recoverErr
				s.mu.Unlock()
			}
		}
	}()
	manifest := handoffManifest{}
	data, err := os.ReadFile(handoffManifestPath(m.paths))
	hasManifest := err == nil
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if hasManifest {
		if err := json.Unmarshal(data, &manifest); err != nil {
			return fmt.Errorf("进程交接清单损坏: %w", err)
		}
		if manifest.Version != 1 || manifest.Services == nil {
			return fmt.Errorf("进程交接清单无效")
		}
		for name, stamp := range manifest.DailyFired {
			if _, err := time.Parse("2006-01-02 15:04", stamp); err != nil || m.sups[name] == nil {
				return fmt.Errorf("服务 %s 的每日重启交接记录无效", name)
			}
		}
		for name, entry := range manifest.Services {
			if _, ok := m.sups[name]; !ok {
				return fmt.Errorf("交接服务 %s 的定义不存在", name)
			}
			if entry.State != StateRunning && entry.State != StateStopped && entry.State != StateFailed {
				return fmt.Errorf("服务 %s 的交接状态无效", name)
			}
			if entry.State == StateRunning {
				if err := validateProcessRecord(entry.Record, name); err != nil {
					return err
				}
			} else if entry.Record != nil {
				return fmt.Errorf("已停止服务 %s 存在矛盾的进程记录", name)
			}
		}
	}
	records := map[string]*processRecord{}
	entries, err := os.ReadDir(filepath.Join(m.paths.Base, "run"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".json") || entry.IsDir() {
			return fmt.Errorf("未知进程记录 %s", entry.Name())
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if _, ok := m.sups[name]; !ok {
			return fmt.Errorf("进程记录 %s 没有对应服务定义", name)
		}
		record, err := readProcessRecord(m.paths, name)
		if err != nil {
			return err
		}
		records[name] = record
	}
	for name, entry := range manifest.Services {
		if entry.State != StateRunning {
			if records[name] != nil {
				return fmt.Errorf("服务 %s 停止状态与进程记录冲突", name)
			}
			continue
		}
		if record := records[name]; record != nil && (record.PID != entry.Record.PID || record.Identity != entry.Record.Identity || record.External != entry.Record.External) {
			return fmt.Errorf("服务 %s 的交接身份不一致", name)
		}
		if records[name] == nil {
			records[name] = entry.Record
		}
	}
	aliveRecords := map[string]bool{}
	processes := map[string]*os.Process{}
	seenPIDs := map[int]string{}
	for name, record := range records {
		if previous, ok := seenPIDs[record.PID]; ok {
			return fmt.Errorf("服务 %s 与 %s 的进程记录使用同一 PID %d", name, previous, record.PID)
		}
		seenPIDs[record.PID] = name
		s := m.sups[name]
		s.mu.Lock()
		busy := s.desired || s.record != nil
		s.mu.Unlock()
		if busy {
			return fmt.Errorf("服务 %s 已有监管", name)
		}
		alive, err := matchingProcess(record)
		if err != nil {
			return err
		}
		aliveRecords[name] = alive
	}
	// A manifest is sufficient to recover a missing live record, but it must be
	// materialized again before the one-shot manifest can be consumed.
	for name, alive := range aliveRecords {
		if alive {
			if err := writeProcessRecord(m.paths, records[name]); err != nil {
				return err
			}
		}
	}
	// Only acquire handles after every record has passed validation.
	for name, alive := range aliveRecords {
		if !alive {
			continue
		}
		process, err := os.FindProcess(records[name].PID)
		if err != nil {
			for _, p := range processes {
				_ = p.Release()
			}
			return err
		}
		processes[name] = process
	}
	for name := range records {
		if !aliveRecords[name] {
			if err := os.Remove(processRecordPath(m.paths, name)); err != nil && !os.IsNotExist(err) {
				for _, p := range processes {
					_ = p.Release()
				}
				return err
			}
		}
	}
	for _, s := range m.sups {
		s.mu.Lock()
		s.blockedErr = nil
		s.mu.Unlock()
	}
	for name, record := range records {
		s := m.sups[name]
		if !aliveRecords[name] {
			if entry, ok := manifest.Services[name]; !ok || entry.State != StateRunning {
				continue
			}
		}
		s.mu.Lock()
		var firstErr error
		if !aliveRecords[name] {
			firstErr = fmt.Errorf("服务在 Agent 升级交接期间退出")
		}
		s.attachRecordLocked(record, processes[name], firstErr)
		s.mu.Unlock()
	}
	m.suppressAutoStart = map[string]bool{}
	for name, entry := range manifest.Services {
		if entry.State != StateRunning {
			m.suppressAutoStart[name] = true
			m.sups[name].mu.Lock()
			m.sups[name].state = entry.State
			m.sups[name].mu.Unlock()
		}
	}
	m.handoffLoaded = hasManifest
	if hasManifest {
		m.dailyFired = map[string]string{}
		for name, stamp := range manifest.DailyFired {
			m.dailyFired[name] = stamp
		}
		m.recoverContainerStates()
	} else {
		_ = os.Remove(containerHandoffPath(m.paths))
	}
	return nil
}

// containerHandoff carries what an upgrade must remember about container
// services; the containers themselves simply go on.
type containerHandoff struct {
	Version    int               `json:"version"`
	States     map[string]State  `json:"states"`
	DailyFired map[string]string `json:"daily_fired,omitempty"`
}

func containerHandoffPath(paths Paths) string {
	return filepath.Join(paths.Base, "run", ".container-handoff.json")
}

// recoverContainerStates keeps a service that was stopped before the upgrade
// from being started by it. Running ones are found by their labels.
func (m *Manager) recoverContainerStates() {
	data, err := os.ReadFile(containerHandoffPath(m.paths))
	if err != nil {
		return
	}
	var saved containerHandoff
	if json.Unmarshal(data, &saved) != nil || saved.Version != 1 {
		return
	}
	for name, state := range saved.States {
		s := m.sups[name]
		if s == nil || !s.isContainer() {
			continue
		}
		if state == StateStopped || state == StateFailed {
			m.suppressAutoStart[name] = true
			s.mu.Lock()
			s.state = state
			s.mu.Unlock()
		}
		if stamp, ok := saved.DailyFired[name]; ok {
			m.dailyFired[name] = stamp
		}
	}
}

func (m *Manager) AddExisting(spec *ServiceSpec, pid int, identity string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if err := spec.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading {
		return fmt.Errorf("Agent 正在升级，服务变更已暂停")
	}
	if m.recoveryErr != nil {
		return m.recoveryErr
	}
	if _, ok := m.sups[spec.Name]; ok {
		return fmt.Errorf("服务名 %q 已存在", spec.Name)
	}
	if err := m.jarConflictLocked(spec); err != nil {
		return err
	}
	if err := m.validateProposedDependenciesLocked(spec); err != nil {
		return err
	}
	for _, path := range []string{m.paths.ServiceSpec(spec.Name), processRecordPath(m.paths, spec.Name)} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return fmt.Errorf("服务配置或进程记录已存在，拒绝覆盖: %s", path)
		}
	}
	if pid < 0 {
		return fmt.Errorf("进程 PID 无效")
	}
	if pid > 0 {
		for _, s := range m.sups {
			s.mu.Lock()
			duplicate := s.record != nil && s.record.PID == pid
			s.mu.Unlock()
			if duplicate {
				return fmt.Errorf("进程 %d 已被其它服务接管", pid)
			}
		}
		actual, err := processIdentity(pid)
		if err != nil {
			return err
		}
		if identity == "" || actual != identity {
			return fmt.Errorf("待接管进程身份已改变")
		}
	}
	if err := SaveServiceSpec(m.paths.ServiceSpec(spec.Name), spec); err != nil {
		return err
	}
	s := NewSupervisor(spec, m.cfg, m.paths)
	if pid > 0 {
		if err := s.AdoptProcess(pid, identity, time.Now(), true); err != nil {
			_ = os.Remove(m.paths.ServiceSpec(spec.Name))
			return err
		}
	}
	m.sups[spec.Name] = s
	return nil
}
