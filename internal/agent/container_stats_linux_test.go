//go:build linux

package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestContainerCgroups(t *testing.T) {
	old := cgroupRoot
	cgroupRoot = "/sys/fs/cgroup"
	t.Cleanup(func() { cgroupRoot = old })
	const v1 = "12:memory:/docker/abc\n5:cpu,cpuacct:/docker/abc\n1:name=systemd:/docker/abc\n0::/\n"
	const v2 = "0::/system.slice/docker-abc.scope\n"
	for _, test := range []struct{ content, controller, want string }{
		{v2, "", "/sys/fs/cgroup/system.slice/docker-abc.scope"},
		{v2, "memory", ""},
		{v1, "", ""}, // the root group is the machine, not the container
		{v1, "memory", "/sys/fs/cgroup/memory/docker/abc"},
		{v1, "cpuacct", "/sys/fs/cgroup/cpu,cpuacct/docker/abc"},
		{"0::/../../etc\n", "", ""},
		{"", "", ""},
	} {
		if got := cgroupDirFrom(test.content, test.controller); got != test.want {
			t.Errorf("%q %q: %q", test.content, test.controller, got)
		}
	}
	dir := t.TempDir()
	for name, content := range map[string]string{"number": "1234\n", "stat": "inactive_file 500\nusage_usec 2000000\n", "max": "max\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n, ok := readCgroupNumber(filepath.Join(dir, "number")); !ok || n != 1234 {
		t.Errorf("number: %d %v", n, ok)
	}
	if _, ok := readCgroupNumber(filepath.Join(dir, "max")); ok {
		t.Error("read a limit of max as a number")
	}
	if n, ok := readCgroupField(filepath.Join(dir, "stat"), "usage_usec"); !ok || n != 2000000 {
		t.Errorf("field: %d %v", n, ok)
	}
	if _, ok := readCgroupField(filepath.Join(dir, "stat"), "missing"); ok {
		t.Error("read a missing field")
	}
	// Whatever the machine uses, a process has some memory and time.
	if containerMemory(os.Getpid()) == 0 {
		t.Error("no memory")
	}
	if used, ok := containerCPUTime(os.Getpid()); !ok || used < 0 || used > 1000*24*time.Hour {
		t.Errorf("cpu: %v %v", used, ok)
	}
}
