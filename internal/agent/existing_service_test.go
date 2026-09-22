package agent

import (
	"os"
	"path/filepath"
	"testing"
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
