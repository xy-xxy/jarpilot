package agent

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type Manager struct {
	jarFilesMu        sync.Mutex // Serializes JAR update, rollback, listing and backup deletion.
	webFilesMu        sync.Mutex // Serializes web snapshots and file mutations across connectors.
	webBackupReceipts map[string]webBackupReceipt
	opMu              sync.Mutex
	startMu           sync.Mutex // serialize dependency checks and starts
	mu                sync.Mutex
	cfg               *AgentConfig
	paths             Paths
	sups              map[string]*Supervisor
	upgrading         bool
	upgradePending    bool
	suppressAutoStart map[string]bool
	handoffLoaded     bool
	recoveryErr       error
	dailyFired        map[string]string
}

func NewManager(cfg *AgentConfig, paths Paths) *Manager {
	return &Manager{cfg: cfg, paths: paths, sups: map[string]*Supervisor{}, dailyFired: map[string]string{}}
}

func (m *Manager) Paths() Paths { return m.paths }

func (m *Manager) LoadAll() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	entries, err := os.ReadDir(m.paths.ServicesDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		spec, err := LoadServiceSpec(filepath.Join(m.paths.ServicesDir(), e.Name()))
		if err != nil {
			log.Printf("跳过无效服务定义 %s: %v", e.Name(), err)
			continue
		}
		if removeNacosStandalone(spec) {
			if err := SaveServiceSpec(filepath.Join(m.paths.ServicesDir(), e.Name()), spec); err != nil {
				log.Printf("Nacos 服务 %s 移除旧 standalone 参数后保存失败: %v", spec.Name, err)
			}
		}
		if changed, inUse := removeRustFSConsoleValue(spec); changed {
			if err := SaveServiceSpec(filepath.Join(m.paths.ServicesDir(), e.Name()), spec); err != nil {
				log.Printf("RustFS 服务 %s 去掉 --console-enable 后多余的 true 后保存失败: %v", spec.Name, err)
			} else {
				log.Printf("RustFS 服务 %s 的启动参数已去掉 --console-enable 后多余的 true（它曾被 RustFS 当作第二个数据目录）", spec.Name)
			}
		} else if inUse != "" {
			log.Printf("RustFS 服务 %s 的启动参数“--console-enable true”里的 true 被 RustFS 当作第二个数据目录 %s，里面已有数据，未自动修改。RustFS 1.0 起会因两个数据目录在同一块磁盘上拒绝启动，换 RustFS 版本前须先迁移数据", spec.Name, inUse)
		}
		m.sups[spec.Name] = NewSupervisor(spec, m.cfg, m.paths)
	}
	return nil
}

func (m *Manager) StartAutoStart() {
	m.mu.Lock()
	if m.upgrading || m.recoveryErr != nil {
		m.mu.Unlock()
		return
	}
	var toStart []*Supervisor
	for name, s := range m.sups {
		if s.Spec().AutoStart && !m.suppressAutoStart[name] {
			toStart = append(toStart, s)
		}
	}
	m.mu.Unlock()
	// 按 start_order（小的先）、同序按名称启动；每个启动后按其 start_delay_seconds 等待
	sort.Slice(toStart, func(i, j int) bool {
		a, b := toStart[i].Spec(), toStart[j].Spec()
		if a.StartOrder != b.StartOrder {
			return a.StartOrder < b.StartOrder
		}
		return a.Name < b.Name
	})
	for _, s := range toStart {
		if m.UpgradeInProgress() {
			return
		}
		spec := s.Spec()
		if state, _, desired := s.startState(); desired {
			if state == StateRunning {
				log.Printf("服务 %s 已恢复监管，保留原 PID %d", spec.Name, s.Status().PID)
			} else {
				log.Printf("服务 %s 已在 %s 状态由监管循环处理", spec.Name, state)
			}
			continue
		}
		log.Printf("自动启动服务 %s (order=%d)", spec.Name, spec.StartOrder)
		if err := m.StartWithDependencies(spec.Name); err != nil {
			log.Printf("启动 %s 失败: %v", spec.Name, err)
		}
		if spec.StartDelaySeconds > 0 {
			log.Printf("等待 %ds 后继续启动后续服务", spec.StartDelaySeconds)
			time.Sleep(time.Duration(spec.StartDelaySeconds) * time.Second)
		}
	}
	m.mu.Lock()
	if m.handoffLoaded && !m.upgrading {
		if err := os.Remove(handoffManifestPath(m.paths)); err != nil && !os.IsNotExist(err) {
			log.Printf("清理进程交接清单失败: %v", err)
		} else {
			_ = os.Remove(containerHandoffPath(m.paths))
			m.handoffLoaded = false
		}
	}
	m.mu.Unlock()
}

// RunDailyRestarts 每日定时重启调度：每 20s 检查一次，命中 HH:MM 的服务重启（同一天同一分钟只触发一次）
func (m *Manager) RunDailyRestarts(stop chan struct{}) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		now := time.Now()
		hm := now.Format("15:04")
		due := m.dailyRestartsDue(now)
		for _, s := range due {
			log.Printf("每日定时重启触发: %s (%s)", s.Spec().Name, hm)
			if err := m.RestartWithDependencies(s.Spec().Name); err != nil {
				log.Printf("定时重启 %s 失败: %v", s.Spec().Name, err)
			}
		}
	}
}

func (m *Manager) dailyRestartsDue(now time.Time) []*Supervisor {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading || m.recoveryErr != nil {
		return nil
	}
	stamp, hm := now.Format("2006-01-02 15:04"), now.Format("15:04")
	var due []*Supervisor
	for _, s := range m.sups {
		spec := s.Spec()
		if spec.DailyRestart == hm && m.dailyFired[spec.Name] != stamp {
			m.dailyFired[spec.Name] = stamp
			due = append(due, s)
		}
	}
	return due
}

func (m *Manager) List() []Status {
	m.mu.Lock()
	sups := make([]*Supervisor, 0, len(m.sups))
	for _, s := range m.sups {
		sups = append(sups, s)
	}
	m.mu.Unlock()
	out := make([]Status, 0, len(sups))
	for _, s := range sups {
		out = append(out, s.Status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) AllSpecs() []*ServiceSpec {
	m.mu.Lock()
	sups := make([]*Supervisor, 0, len(m.sups))
	for _, s := range m.sups {
		sups = append(sups, s)
	}
	m.mu.Unlock()
	out := make([]*ServiceSpec, 0, len(sups))
	for _, s := range sups {
		out = append(out, s.Spec())
	}
	return out
}

func (m *Manager) Get(name string) (*Supervisor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sups[name]
	if !ok {
		return nil, fmt.Errorf("服务 %q 不存在", name)
	}
	return s, nil
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// jarConflictLocked 检查 jar 路径是否已被其它服务占用；需持有 m.mu
func (m *Manager) jarConflictLocked(spec *ServiceSpec) error {
	if spec.JarPath == "" {
		return nil
	}
	want := filepath.Clean(spec.JarPath)
	for name, s := range m.sups {
		if name == spec.Name {
			continue
		}
		other := s.Spec().JarPath
		if other != "" && pathsEqual(filepath.Clean(other), want) {
			return fmt.Errorf("jar 路径已被服务 %q 使用: %s", name, spec.JarPath)
		}
	}
	return nil
}

func (m *Manager) Add(spec *ServiceSpec) error {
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
		return fmt.Errorf("服务名 %q 已存在，换一个名称", spec.Name)
	}
	if err := m.jarConflictLocked(spec); err != nil {
		return err
	}
	if err := m.validateProposedDependenciesLocked(spec); err != nil {
		return err
	}
	if err := SaveServiceSpec(m.paths.ServiceSpec(spec.Name), spec); err != nil {
		return err
	}
	m.sups[spec.Name] = NewSupervisor(spec, m.cfg, m.paths)
	return nil
}

// Upsert 新增或更新定义；更新对运行中的进程在下次重启时生效
func (m *Manager) Upsert(spec *ServiceSpec) (created bool, err error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.upsertLocked(spec)
}

// upsertLocked requires opMu; callers that also mutate a web directory keep
// the directory and service definition under the same serialized operation.
func (m *Manager) upsertLocked(spec *ServiceSpec) (created bool, err error) {
	if err := spec.Validate(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading {
		return false, fmt.Errorf("Agent 正在升级，服务变更已暂停")
	}
	if m.recoveryErr != nil {
		return false, m.recoveryErr
	}
	if err := m.jarConflictLocked(spec); err != nil {
		return false, err
	}
	if err := m.validateProposedDependenciesLocked(spec); err != nil {
		return false, err
	}
	if current := m.sups[spec.Name]; current != nil && current.isDeploying() {
		return false, fmt.Errorf("服务 %s 正在发布，请等待完成后修改配置", spec.Name)
	}
	if current := m.sups[spec.Name]; current != nil {
		if err := keepContainerFields(spec, current.Spec()); err != nil {
			return false, err
		}
	} else if spec.Container != nil {
		return false, fmt.Errorf("容器服务请在“添加服务 → 容器”部署")
	}
	if err := SaveServiceSpec(m.paths.ServiceSpec(spec.Name), spec); err != nil {
		return false, err
	}
	if sup, ok := m.sups[spec.Name]; ok {
		sup.SetSpec(spec)
		return false, nil
	}
	m.sups[spec.Name] = NewSupervisor(spec, m.cfg, m.paths)
	return true, nil
}

func (m *Manager) Remove(name string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if m.upgrading {
		m.mu.Unlock()
		return fmt.Errorf("Agent 正在升级，服务变更已暂停")
	}
	if m.recoveryErr != nil {
		err := m.recoveryErr
		m.mu.Unlock()
		return err
	}
	sup, ok := m.sups[name]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("服务 %q 不存在", name)
	}
	if err := sup.Stop(); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.sups, name)
	delete(m.dailyFired, name)
	delete(m.suppressAutoStart, name)
	m.mu.Unlock()
	if err := os.Remove(m.paths.ServiceSpec(name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	sups := make([]*Supervisor, 0, len(m.sups))
	for _, s := range m.sups {
		sups = append(sups, s)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range sups {
		s := s
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.isContainer() {
				s.releaseContainer() // it belongs to Docker, not to the Agent
				return
			}
			if err := s.Stop(); err != nil {
				log.Printf("停止 %s: %v", s.Spec().Name, err)
			}
		}()
	}
	wg.Wait()
}
