package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestMachineEnvRevisionValidationAndControl(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	before, err := readMachineEnv(paths)
	if err != nil || len(before.Values) != 0 || before.Revision == "" {
		t.Fatalf("initial machine env: %+v %v", before, err)
	}
	cfg := &AgentConfig{}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	request := func(action string, payload any) (MachineEnvResult, error) {
		data, _ := json.Marshal(payload)
		result, err := c.handle(&proto.Message{Action: action, Payload: data})
		if err != nil {
			return MachineEnvResult{}, err
		}
		var decoded MachineEnvResult
		err = json.Unmarshal(result, &decoded)
		return decoded, err
	}
	updated, err := request(proto.ActionMachineEnvSet, MachineEnvPayload{Expected: before.Revision, Values: map[string]string{"APP_PROFILE": "production", "JAVA_HOME": "/opt/jdk17"}})
	if err != nil || updated.Revision == before.Revision || updated.Values["APP_PROFILE"] != "production" {
		t.Fatalf("machine env update: %+v %v", updated, err)
	}
	if _, err := request(proto.ActionMachineEnvSet, MachineEnvPayload{Expected: before.Revision, Values: map[string]string{}}); err == nil {
		t.Fatal("stale revision was accepted")
	}
	if _, err := request(proto.ActionMachineEnvSet, MachineEnvPayload{Expected: updated.Revision, Values: map[string]string{"BAD-NAME": "x"}}); err == nil {
		t.Fatal("invalid variable name was accepted")
	}
	got, err := request(proto.ActionMachineEnvGet, nil)
	if err != nil || got.Revision != updated.Revision || got.Values["JAVA_HOME"] != "/opt/jdk17" {
		t.Fatalf("machine env read: %+v %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(paths.MachineEnv())
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("machine env file permissions: %v %v", info, err)
		}
	}
}

func TestMachineEnvAppliesToFutureManagedStarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is Unix-only")
	}
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if _, err := writeMachineEnv(paths, map[string]string{"JP_MACHINE_TEST": "first", "JP_OVERLAP_TEST": "machine"}); err != nil {
		t.Fatal(err)
	}
	spec := &ServiceSpec{Name: "env-test", Exec: []string{"/bin/sh", "-c", `printf '%s:%s\n' "$JP_MACHINE_TEST" "$JP_OVERLAP_TEST"`}, Env: map[string]string{"JP_OVERLAP_TEST": "service"}}
	sup := NewSupervisor(spec, &AgentConfig{}, paths)
	waitLog := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			data, _ := os.ReadFile(paths.ServiceLog(spec.Name))
			if strings.Contains(string(data), want) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("service log did not contain %q", want)
	}
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	waitLog("first:service")
	if err := sup.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := writeMachineEnv(paths, map[string]string{"JP_MACHINE_TEST": "second", "JP_OVERLAP_TEST": "machine"}); err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	waitLog("second:service")
	_ = sup.Stop()
	if _, err := os.Stat(filepath.Join(paths.Base, "machine_env.json")); err != nil {
		t.Fatal(err)
	}
}
