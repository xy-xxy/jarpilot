package agent

import (
	"os"
	"path/filepath"

	"jarpilot/internal/datadir"
	"jarpilot/internal/version"
)

// Version mirrors version.Version (set by the build); tests may override it.
var Version = version.Version

// DefaultDataDir 使用真实可执行文件旁的 jarpilot-agent 文件夹，可用 JARPILOT_HOME 覆盖。
func DefaultDataDir() string {
	return datadir.Default("JARPILOT_HOME", "jarpilot-agent")
}

type Paths struct {
	Base string
}

func NewPaths(base string) Paths { return Paths{Base: base} }

func (p Paths) AgentConfig() string { return filepath.Join(p.Base, "agent.yaml") }
func (p Paths) MachineEnv() string  { return filepath.Join(p.Base, "machine_env.json") }
func (p Paths) ServicesDir() string { return filepath.Join(p.Base, "services") }
func (p Paths) ServiceSpec(name string) string {
	return filepath.Join(p.ServicesDir(), name+".yaml")
}
func (p Paths) LogsDir() string { return filepath.Join(p.Base, "logs") }
func (p Paths) ServiceLog(name string) string {
	return filepath.Join(p.LogsDir(), name+".log")
}
func (p Paths) AgentLog() string            { return filepath.Join(p.LogsDir(), "agent.log") }
func (p Paths) AppsDir() string             { return filepath.Join(p.Base, "apps") }
func (p Paths) NacosDir(name string) string { return filepath.Join(p.AppsDir(), name, "nacos") }
func (p Paths) BackupsDir() string          { return filepath.Join(p.Base, "backups") }
func (p Paths) JDKDir() string              { return filepath.Join(p.Base, "jdk") }

func (p Paths) EnsureDirs() error {
	dirs := []string{p.Base, p.ServicesDir(), p.LogsDir(), p.AppsDir(), p.BackupsDir()}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}
