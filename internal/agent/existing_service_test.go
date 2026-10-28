package agent

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestRegisterExistingFileNeverStarts(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(t.TempDir(), "existing app.jar")
	if err := os.WriteFile(jar, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(&AgentConfig{}, paths)
	p := ExistingServicePayload{Spec: ServiceSpec{Name: "existing", JarPath: jar, AutoStart: true}}
	if err := m.RegisterExisting(p); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Get("existing")
	if status := s.Status(); status.State != StateStopped || status.PID != 0 {
		t.Fatalf("registration launched business: %+v", status)
	}
	p.Spec.Name = "duplicate"
	if err := m.RegisterExisting(p); err == nil {
		t.Fatal("duplicate jar accepted")
	}
	if data, _ := os.ReadFile(jar); string(data) != "existing" {
		t.Fatal("existing jar changed")
	}
}

func TestRegisterExistingRedisPIDWhenAvailable(t *testing.T) {
	bin, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server is not installed")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	dir := t.TempDir()
	conf := filepath.Join(dir, "redis.conf")
	if err := os.WriteFile(conf, []byte(fmt.Sprintf("bind 127.0.0.1\nport %d\ndaemonize no\nsave \"\"\nappendonly no\ndir %q\n", port, dir)), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, conf)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var details map[string]any
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		details, err = InspectExisting(cmd.Process.Pid)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("Redis PID could not be inspected: %v", err)
	}
	if details["kind"] != "redis" {
		t.Fatalf("wrong process kind: %+v", details)
	}
	processes, err := ListManagedProcesses()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range processes {
		if item.PID == cmd.Process.Pid && item.Kind == "redis" {
			found = true
		}
	}
	if !found {
		t.Fatalf("running Redis PID was not discovered: %+v", processes)
	}
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(&AgentConfig{}, paths)
	spec := ServiceSpec{Name: "adopted-redis", Kind: "redis", Exec: []string{details["executable"].(string), conf}, WorkDir: dir}
	unsafe := spec
	unsafe.Exec = []string{spec.Exec[0], filepath.Join(dir, "missing.conf")}
	if err := mgr.RegisterExisting(ExistingServicePayload{Spec: unsafe, PID: cmd.Process.Pid, Identity: details["identity"].(string)}); err == nil {
		t.Fatal("Redis with a missing configuration file was accepted")
	}
	if err := mgr.RegisterExisting(ExistingServicePayload{Spec: spec, PID: cmd.Process.Pid, Identity: "wrong"}); err == nil {
		t.Fatal("wrong process identity was accepted")
	}
	if err := mgr.RegisterExisting(ExistingServicePayload{Spec: spec, PID: cmd.Process.Pid, Identity: details["identity"].(string)}); err != nil {
		t.Fatal(err)
	}
	sup, err := mgr.Get(spec.Name)
	if err != nil || sup.Status().PID != cmd.Process.Pid {
		t.Fatalf("Redis PID was not adopted: %v %+v", err, sup)
	}
}

func TestExistingRedisAcceptsVerifiedOptionsWithoutConfigFile(t *testing.T) {
	for _, command := range [][]string{{"/usr/bin/redis-server"}, {"/usr/bin/redis-server", "--port", "6380"}} {
		if err := validateExistingRedisArgs(command); err != nil {
			t.Fatalf("valid Redis command %v: %v", command, err)
		}
	}
	if err := validateExistingRedisArgs([]string{"/usr/bin/redis-server", "relative.conf"}); err == nil {
		t.Fatal("relative Redis config accepted")
	}
}

func TestRedisRewrittenProcessTitleIsNotTreatedAsConfig(t *testing.T) {
	for _, args := range [][]string{{"redis-server 127.0.0.1:6379"}, {"redis-server *:6379", ""}, {"/usr/bin/redis-server", ""}} {
		if !redisProcessTitleReplaced(args) {
			t.Fatalf("rewritten Redis command accepted: %q", args)
		}
	}
	if redisProcessTitleReplaced([]string{"/usr/bin/redis-server", "/etc/redis/redis.conf"}) {
		t.Fatal("real Redis config was discarded")
	}
}

func TestRegisterExistingRejectsInvalidInputs(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, nil)
	for _, p := range []ExistingServicePayload{
		{Spec: ServiceSpec{Name: "missing", JarPath: filepath.Join(t.TempDir(), "missing.jar")}},
		{Spec: ServiceSpec{Name: "relative", JarPath: "relative.jar"}},
		{Spec: ServiceSpec{Name: "exec", JarPath: spec.JarPath, Exec: []string{"echo", "bad"}}},
		{Spec: ServiceSpec{Name: "dir", JarPath: t.TempDir()}},
		{Spec: ServiceSpec{Name: "pid", JarPath: spec.JarPath}, PID: -1},
		{Spec: ServiceSpec{Name: "identity", JarPath: spec.JarPath}, PID: os.Getpid()},
		{Spec: ServiceSpec{Name: "non_java", JarPath: spec.JarPath}, PID: os.Getpid(), Identity: "not-java"},
	} {
		if err := c.mgr.RegisterExisting(p); err == nil {
			t.Fatalf("accepted invalid %+v", p)
		}
	}
	if len(c.mgr.List()) != 0 {
		t.Fatal("failed registration left service definitions")
	}
}
