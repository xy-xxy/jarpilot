package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// rustfsVolumes reads RustFS's command line as RustFS does: --address and
// --console-address take a value, --console-enable is a flag without one,
// and every other word after "server" is a data directory.
func rustfsVolumes(exec []string) []string {
	var volumes []string
	for i := 2; i < len(exec); i++ {
		switch {
		case exec[i] == "--address" || exec[i] == "--console-address":
			i++
		case strings.HasPrefix(exec[i], "--"):
		default:
			volumes = append(volumes, exec[i])
		}
	}
	return volumes
}

// A deployed RustFS gets exactly one data directory, with its console on.
func TestRustFSIsGivenOneDataDirectory(t *testing.T) {
	p := proto.BinaryServiceInstallPayload{Name: "RustFS", Kind: "rustfs", Bind: "0.0.0.0", Port: 9000, ConsolePort: 9001}
	spec := binaryServiceSpec(p, `E:/jarpilot-agent/apps/RustFS`, `E:/RustFS/data`, "user", "password")
	if got := rustfsVolumes(spec.Exec); !reflect.DeepEqual(got, []string{`E:/RustFS/data`}) {
		t.Fatalf("RustFS data directories %q from %q", got, spec.Exec)
	}
	if !strings.Contains(strings.Join(spec.Exec, " "), "--console-enable --console-address 0.0.0.0:9001") {
		t.Fatalf("console not enabled: %q", spec.Exec)
	}
}

// Services deployed with "--console-enable true" lose the "true" on load when
// RustFS never stored anything in WorkDir/true, and keep it when it did.
func TestOldRustFSArgsAreRepairedOnLoad(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	old := func(name, kind string) *ServiceSpec {
		work := filepath.Join(paths.AppsDir(), name)
		if err := os.MkdirAll(work, 0o755); err != nil {
			t.Fatal(err)
		}
		return &ServiceSpec{Name: name, Kind: kind, WorkDir: work,
			Exec: []string{filepath.Join(work, "bin", "rustfs"), "server", "--address", "0.0.0.0:9000", "--console-enable", "true", "--console-address", "0.0.0.0:9001", filepath.Join(paths.Base, "storage", name)}}
	}
	specs := map[string]*ServiceSpec{"fresh": old("fresh", "rustfs"), "empty": old("empty", "rustfs"), "used": old("used", "rustfs"), "minio": old("minio", "minio")}
	if err := os.MkdirAll(filepath.Join(specs["empty"].WorkDir, "true"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(specs["used"].WorkDir, "true", ".rustfs.sys"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, spec := range specs {
		if err := SaveServiceSpec(filepath.Join(paths.ServicesDir(), name+".yaml"), spec); err != nil {
			t.Fatal(err)
		}
	}
	mgr := NewManager(&AgentConfig{}, paths)
	if err := mgr.LoadAll(); err != nil {
		t.Fatal(err)
	}
	for name, wantTrue := range map[string]bool{"fresh": false, "empty": false, "used": true, "minio": true} {
		sup, err := mgr.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := LoadServiceSpec(filepath.Join(paths.ServicesDir(), name+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, exec := range [][]string{sup.Spec().Exec, saved.Exec} {
			if hasTrue := strings.Contains(strings.Join(exec, " "), "--console-enable true"); hasTrue != wantTrue {
				t.Fatalf("%s: %q", name, exec)
			}
			if !wantTrue && !reflect.DeepEqual(rustfsVolumes(exec), []string{filepath.Join(paths.Base, "storage", name)}) {
				t.Fatalf("%s: data directories %q", name, rustfsVolumes(exec))
			}
		}
	}
}
