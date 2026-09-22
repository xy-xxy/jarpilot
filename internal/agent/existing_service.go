package agent

import (
	"fmt"
	"os"
	"path/filepath"
)

type ExistingServicePayload struct {
	Spec     ServiceSpec `json:"spec"`
	PID      int         `json:"pid,omitempty"`
	Identity string      `json:"identity,omitempty"`
}

// InspectExisting reads metadata only; registering or signalling requires a
// separate authenticated request and another process-identity check.
func InspectExisting(pid int) (map[string]any, error) {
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
	return map[string]any{"pid": p.PID, "identity": p.Identity, "jar": jar, "workdir": p.WorkingDir,
		"java_home": filepath.Dir(filepath.Dir(p.Executable)), "jvm_opts": p.Args[1:index], "args": p.Args[index+2:]}, nil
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
	if len(p.Spec.Exec) != 0 || p.Spec.JarPath == "" {
		return fmt.Errorf("已有服务必须使用 JAR 路径，不能指定 exec 命令")
	}
	if err := p.Spec.Validate(); err != nil {
		return err
	}
	fi, err := os.Stat(p.Spec.JarPath)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("目标机器上的 JAR 文件不存在或不是普通文件")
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
		proc, err := inspectJavaProcess(p.PID)
		if err != nil {
			return err
		}
		if proc.Identity != p.Identity {
			return fmt.Errorf("进程已变化，请重新读取进程信息")
		}
		actual, err := existingJarPath(proc)
		if err != nil {
			return err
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
