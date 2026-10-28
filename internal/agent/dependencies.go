package agent

import (
	"fmt"
	"strings"
	"time"
)

const dependencyStartTimeout = 30 * time.Second

type dependencyStep struct {
	name string
	sup  *Supervisor
}

// Existing missing names are allowed while editing so services can be
// registered in either order. A cycle among known services is rejected now.
func (m *Manager) validateProposedDependenciesLocked(proposed *ServiceSpec) error {
	state := make(map[string]int)
	var visit func(string) error
	visit = func(name string) error {
		if state[name] == 2 {
			return nil
		}
		if state[name] == 1 {
			return fmt.Errorf("服务启动依赖形成循环，涉及 %s", name)
		}
		var spec *ServiceSpec
		if name == proposed.Name {
			spec = proposed
		} else if sup := m.sups[name]; sup != nil {
			spec = sup.Spec()
		}
		if spec == nil {
			return nil
		}
		state[name] = 1
		for _, dependency := range spec.DependsOn {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		state[name] = 2
		return nil
	}
	return visit(proposed.Name)
}

// dependencyPlan validates every service that still needs to start before
// starting any process. An already running prerequisite is sufficient.
func (m *Manager) dependencyPlan(name string) ([]dependencyStep, error) {
	m.mu.Lock()
	sups := make(map[string]*Supervisor, len(m.sups))
	for key, sup := range m.sups {
		sups[key] = sup
	}
	m.mu.Unlock()
	plan := make([]dependencyStep, 0)
	state := make(map[string]int)
	stack := make([]string, 0)
	var visit func(string) error
	visit = func(current string) error {
		if state[current] == 2 {
			return nil
		}
		if state[current] == 1 {
			return fmt.Errorf("服务启动依赖形成循环: %s → %s", strings.Join(stack, " → "), current)
		}
		sup := sups[current]
		if sup == nil {
			return fmt.Errorf("依赖服务 %s 不存在，请先在本机添加", current)
		}
		// A running B already satisfies A's prerequisite. Its own dependencies
		// are relevant only when B itself needs to be started.
		if current != name {
			if currentState, _, _ := sup.startState(); currentState == StateRunning {
				state[current] = 2
				plan = append(plan, dependencyStep{name: current, sup: sup})
				return nil
			}
		}
		state[current] = 1
		stack = append(stack, current)
		for _, dependency := range sup.Spec().DependsOn {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		state[current] = 2
		plan = append(plan, dependencyStep{name: current, sup: sup})
		return nil
	}
	if err := visit(name); err != nil {
		return nil, err
	}
	return plan, nil
}

func waitDependencyRunning(step dependencyStep) error {
	deadline := time.Now().Add(dependencyStartTimeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, errText, _ := step.sup.startState()
		switch state {
		case StateRunning:
			return nil
		case StateFailed, StateStopped:
			if errText == "" {
				errText = string(state)
			}
			return fmt.Errorf("依赖服务 %s 未能启动: %s", step.name, errText)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待依赖服务 %s 运行超时（30 秒）", step.name)
		}
		<-ticker.C
	}
}

func startPrerequisites(plan []dependencyStep) error {
	for _, step := range plan[:len(plan)-1] {
		state, _, _ := step.sup.startState()
		if state == StateRunning {
			continue
		}
		if err := step.sup.Start(); err != nil {
			return fmt.Errorf("启动依赖服务 %s 失败: %w", step.name, err)
		}
		if err := waitDependencyRunning(step); err != nil {
			return err
		}
	}
	return nil
}

// StartWithDependencies starts only missing prerequisites. An already active
// target is left alone, including during Agent process handoff.
func (m *Manager) StartWithDependencies(name string) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.opMu.Lock()
	defer m.opMu.Unlock()
	root, err := m.Get(name)
	if err != nil {
		return err
	}
	state, _, active := root.startState()
	if active && (state == StateRunning || state == StateStarting) {
		return nil
	}
	plan, err := m.dependencyPlan(name)
	if err != nil {
		return err
	}
	if err := startPrerequisites(plan); err != nil {
		return err
	}
	return plan[len(plan)-1].sup.Start()
}

func (m *Manager) RestartWithDependencies(name string) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.opMu.Lock()
	defer m.opMu.Unlock()
	plan, err := m.dependencyPlan(name)
	if err != nil {
		return err
	}
	if err := startPrerequisites(plan); err != nil {
		return err
	}
	return plan[len(plan)-1].sup.Restart()
}

// EnsureDependencies is used by deployment and rollback before they relaunch
// a service; those flows hold their own deployment locks on the target.
func (m *Manager) EnsureDependencies(name string) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.opMu.Lock()
	defer m.opMu.Unlock()
	plan, err := m.dependencyPlan(name)
	if err != nil {
		return err
	}
	return startPrerequisites(plan)
}
