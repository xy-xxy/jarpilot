package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type runningNginxProcess struct {
	PID        int
	Executable string
	Args       []string
}

// NginxDiscovery contains only values observed from a live nginx process or
// existing configuration paths. Discovery never saves or starts anything.
type NginxDiscovery struct {
	PID      int    `json:"pid"`
	Bin      string `json:"bin"`
	Prefix   string `json:"prefix,omitempty"`
	ConfDir  string `json:"conf_dir,omitempty"`
	ConfFile string `json:"conf_file,omitempty"`
}

func nginxLaunchArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	if strings.HasPrefix(args[0], "nginx: worker process") || strings.HasPrefix(args[0], "nginx: cache ") {
		return nil
	}
	if strings.HasPrefix(args[0], "nginx: master process ") {
		return strings.Fields(strings.TrimPrefix(args[0], "nginx: master process "))
	}
	return args
}

func nginxFlagValue(args []string, flag string) string {
	for i := 1; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], flag) && len(args[i]) > len(flag) {
			return args[i][len(flag):]
		}
	}
	return ""
}

func nginxDiscoveryFromProcess(p runningNginxProcess) (NginxDiscovery, bool) {
	if p.PID <= 0 || !filepath.IsAbs(p.Executable) || !strings.EqualFold(filepath.Base(p.Executable), "nginx") && !strings.EqualFold(filepath.Base(p.Executable), "nginx.exe") {
		return NginxDiscovery{}, false
	}
	args := nginxLaunchArgs(p.Args)
	if len(args) == 0 {
		return NginxDiscovery{}, false
	}
	out := NginxDiscovery{PID: p.PID, Bin: p.Executable}
	if prefix := nginxFlagValue(args, "-p"); filepath.IsAbs(prefix) {
		out.Prefix = filepath.Clean(prefix)
	}
	if conf := nginxFlagValue(args, "-c"); conf != "" {
		if !filepath.IsAbs(conf) && out.Prefix != "" {
			conf = filepath.Join(out.Prefix, conf)
		}
		if filepath.IsAbs(conf) {
			out.ConfFile = filepath.Clean(conf)
			out.ConfDir = filepath.Dir(out.ConfFile)
		}
	}
	if out.ConfDir == "" {
		if out.Prefix != "" {
			if info, err := os.Stat(filepath.Join(out.Prefix, "conf")); err == nil && info.IsDir() {
				out.ConfDir = filepath.Join(out.Prefix, "conf")
			}
		}
		if out.ConfDir == "" && runtime.GOOS == "linux" {
			if info, err := os.Stat("/etc/nginx"); err == nil && info.IsDir() {
				out.ConfDir = "/etc/nginx"
			}
		}
	}
	return out, true
}

func DiscoverRunningNginx() ([]NginxDiscovery, error) {
	processes, err := listRunningNginxProcesses()
	if err != nil {
		return nil, err
	}
	out := make([]NginxDiscovery, 0)
	sort.Slice(processes, func(i, j int) bool { return processes[i].PID < processes[j].PID })
	seen := make(map[string]bool)
	for _, process := range processes {
		candidate, ok := nginxDiscoveryFromProcess(process)
		if !ok {
			continue
		}
		key := candidate.Bin + "\x00" + candidate.Prefix + "\x00" + candidate.ConfFile
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, candidate)
		if len(out) >= 32 {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, nil
}
