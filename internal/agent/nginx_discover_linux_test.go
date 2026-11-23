package agent

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDiscoverRunningCrestLinuxProcess(t *testing.T) {
	source, err := os.Open("/bin/sh")
	if err != nil {
		t.Skipf("shell unavailable: %v", err)
	}
	defer source.Close()
	bin := filepath.Join(t.TempDir(), "crest")
	output, err := os.OpenFile(bin, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(output, source); err != nil {
		output.Close()
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-c", "trap ':' TERM; while :; do sleep 1; done")
	if err := cmd.Start(); err != nil {
		t.Skipf("temporary executable unavailable: %v", err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		found, err := listRunningNginxProcesses()
		if err != nil {
			t.Fatal(err)
		}
		for _, process := range found {
			if process.PID == cmd.Process.Pid {
				candidate, ok := nginxDiscoveryFromProcess(process)
				if !ok {
					t.Fatal("running Crest was listed but rejected by metadata parser")
				}
				if candidate.Type != "crest" || candidate.Bin != bin {
					t.Fatalf("wrong Crest candidate: %+v", candidate)
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("running Crest executable was not discovered")
}
