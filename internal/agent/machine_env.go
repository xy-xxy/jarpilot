package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

var machineEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type machineEnvFile struct {
	Values map[string]string `json:"values"`
}

type MachineEnvPayload struct {
	Values   map[string]string `json:"values"`
	Expected string            `json:"expected"`
}

type MachineEnvResult struct {
	Values   map[string]string `json:"values"`
	Revision string            `json:"revision"`
}

func validateMachineEnv(values map[string]string) error {
	if len(values) > 128 {
		return fmt.Errorf("机器环境变量最多 128 项")
	}
	total := 0
	for name, value := range values {
		if !machineEnvName.MatchString(name) {
			return fmt.Errorf("环境变量名 %q 无效", name)
		}
		if strings.IndexByte(value, 0) >= 0 || strings.ContainsAny(value, "\r\n") || len(value) > 8192 {
			return fmt.Errorf("环境变量 %s 的值不能含换行/NUL，且最多 8192 字节", name)
		}
		total += len(name) + len(value)
	}
	if total > 64<<10 {
		return fmt.Errorf("机器环境变量总大小最多 64 KiB")
	}
	return nil
}

func machineEnvRevision(values map[string]string) string {
	encoded, _ := json.Marshal(values)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func readMachineEnv(paths Paths) (MachineEnvResult, error) {
	path := paths.MachineEnv()
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		values := map[string]string{}
		return MachineEnvResult{Values: values, Revision: machineEnvRevision(values)}, nil
	}
	if err != nil {
		return MachineEnvResult{}, err
	}
	if !info.Mode().IsRegular() {
		return MachineEnvResult{}, fmt.Errorf("机器环境变量文件不是普通文件")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return MachineEnvResult{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return MachineEnvResult{}, err
	}
	var saved machineEnvFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return MachineEnvResult{}, fmt.Errorf("机器环境变量文件无效: %w", err)
	}
	if saved.Values == nil {
		saved.Values = map[string]string{}
	}
	if err := validateMachineEnv(saved.Values); err != nil {
		return MachineEnvResult{}, err
	}
	return MachineEnvResult{Values: saved.Values, Revision: machineEnvRevision(saved.Values)}, nil
}

func writeMachineEnv(paths Paths, values map[string]string) (MachineEnvResult, error) {
	if err := validateMachineEnv(values); err != nil {
		return MachineEnvResult{}, err
	}
	if values == nil {
		values = map[string]string{}
	}
	data, err := json.MarshalIndent(machineEnvFile{Values: values}, "", "  ")
	if err != nil {
		return MachineEnvResult{}, err
	}
	if err := os.MkdirAll(paths.Base, 0o755); err != nil {
		return MachineEnvResult{}, err
	}
	f, err := os.CreateTemp(paths.Base, ".machine-env-*.tmp")
	if err != nil {
		return MachineEnvResult{}, err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return MachineEnvResult{}, err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return MachineEnvResult{}, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return MachineEnvResult{}, err
	}
	if err := f.Close(); err != nil {
		return MachineEnvResult{}, err
	}
	if err := os.Rename(f.Name(), paths.MachineEnv()); err != nil {
		return MachineEnvResult{}, err
	}
	return MachineEnvResult{Values: values, Revision: machineEnvRevision(values)}, nil
}

func serviceEnvironment(machine, service map[string]string) []string {
	keys := func(values map[string]string) []string {
		out := make([]string, 0, len(values))
		for key := range values {
			out = append(out, key)
		}
		sort.Strings(out)
		return out
	}
	env := os.Environ()
	for _, key := range keys(machine) {
		env = append(env, key+"="+machine[key])
	}
	for _, key := range keys(service) {
		env = append(env, key+"="+service[key])
	}
	return env
}
