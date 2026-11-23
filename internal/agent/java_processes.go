package agent

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// JavaProcess is an advisory picker entry. InspectExisting rechecks the
// executable, -jar arguments and process identity before adoption.
type JavaProcess struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	Jar  string `json:"jar,omitempty"`
	Kind string `json:"kind,omitempty"`
}

func managedProcessKind(executable, jar string) string {
	if javaProcessName(executable) != "" {
		if isNacosJar(jar) {
			return "nacos"
		}
		return "java"
	}
	name := strings.ToLower(filepath.Base(executable))
	// Redis may rewrite its process title to "redis-server 127.0.0.1:6379".
	if strings.HasPrefix(name, "redis-server ") {
		name = "redis-server"
	}
	if runtime.GOOS == "windows" {
		name = strings.TrimSuffix(name, ".exe")
	}
	switch name {
	case "redis-server":
		return "redis"
	case "minio":
		return "minio"
	case "rustfs":
		return "rustfs"
	}
	return ""
}

func isNacosJar(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return name == "nacos-server.jar" || strings.HasPrefix(name, "nacos-server-") && strings.HasSuffix(name, ".jar")
}

func ListManagedProcesses() ([]JavaProcess, error) {
	candidates, err := listJavaProcessCandidates()
	if err != nil {
		return nil, err
	}
	return filterManagedProcesses(candidates), nil
}

func filterManagedProcesses(candidates []JavaProcess) []JavaProcess {
	result := make([]JavaProcess, 0, len(candidates))
	seen := make(map[int]bool)
	for _, item := range candidates {
		kind := item.Kind
		if kind == "" {
			kind = managedProcessKind(item.Name, item.Jar)
		}
		if item.PID <= 0 || kind == "" || seen[item.PID] {
			continue
		}
		seen[item.PID] = true
		item.Kind = kind
		if kind != "java" && kind != "nacos" {
			item.Jar = ""
		}
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PID < result[j].PID })
	if len(result) > 200 {
		result = result[:200]
	}
	return result
}

func javaProcessName(path string) string {
	name := filepath.Base(path)
	if runtime.GOOS == "windows" {
		if strings.EqualFold(name, "java.exe") {
			return "java.exe"
		}
		if strings.EqualFold(name, "javaw.exe") {
			return "javaw.exe"
		}
		return ""
	}
	if name == "java" || name == "javaw" {
		return name
	}
	return ""
}

func ListJavaProcesses() ([]JavaProcess, error) {
	candidates, err := listJavaProcessCandidates()
	if err != nil {
		return nil, err
	}
	return filterJavaProcesses(candidates), nil
}

func filterJavaProcesses(candidates []JavaProcess) []JavaProcess {
	result := make([]JavaProcess, 0, len(candidates))
	seen := make(map[int]bool)
	for _, candidate := range candidates {
		name := javaProcessName(candidate.Name)
		if candidate.PID <= 0 || name == "" || seen[candidate.PID] {
			continue
		}
		seen[candidate.PID] = true
		result = append(result, JavaProcess{PID: candidate.PID, Name: name, Jar: candidate.Jar})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PID < result[j].PID })
	if len(result) > 200 {
		result = result[:200]
	}
	return result
}
