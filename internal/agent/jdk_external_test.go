package agent

import (
	"os"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func TestRegisterExistingJDKOnlyManagesRecord(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	paths := NewPaths(base)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(base, "system-jdk")
	if err := os.MkdirAll(filepath.Join(existing, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	java := jdkJavaPath(existing)
	if err := os.WriteFile(java, []byte("launcher"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Connector{paths: paths}
	if _, err := c.JdkRegister(proto.JdkRegisterPayload{Name: "system25", Path: existing}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.JdkRegister(proto.JdkRegisterPayload{Name: "system25", Path: existing}); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	list, err := c.JdkList()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].External || !list[0].HasJava || list[0].Path != existing {
		t.Fatalf("registered JDK missing: %+v", list)
	}
	reloaded := &Connector{paths: paths}
	list, err = reloaded.JdkList()
	if err != nil || len(list) != 1 || !list[0].External {
		t.Fatalf("registration not persisted: %+v %v", list, err)
	}
	if _, err := reloaded.JdkUnregister("system25"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(java); err != nil {
		t.Fatalf("unregister deleted machine JDK: %v", err)
	}
	list, err = reloaded.JdkList()
	if err != nil || len(list) != 0 {
		t.Fatalf("unregister kept entry: %+v %v", list, err)
	}
	if _, err := reloaded.JdkRegister(proto.JdkRegisterPayload{Name: "bad", Path: filepath.Join(base, "missing")}); err == nil {
		t.Fatal("missing JDK accepted")
	}
}
