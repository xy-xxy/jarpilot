package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNginxDiscoveryUsesOnlyLiveProcessMetadata(t *testing.T) {
	base := t.TempDir()
	bin := filepath.Join(base, "nginx")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	conf := filepath.Join(base, "conf", "nginx.conf")
	p := runningNginxProcess{PID: 123, Executable: bin, Args: []string{bin, "-p", base, "-c", conf}}
	got, ok := nginxDiscoveryFromProcess(p)
	if !ok || got.PID != 123 || got.Bin != bin || got.Prefix != base || got.ConfDir != filepath.Dir(conf) || got.ConfFile != conf {
		t.Fatalf("discovery = %+v, %v", got, ok)
	}
	if _, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 124, Executable: bin, Args: []string{"nginx: worker process"}}); ok {
		t.Fatal("worker process was offered as a distinct nginx installation")
	}
	if _, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 125, Executable: filepath.Join(base, "not-nginx"), Args: []string{"nginx"}}); ok {
		t.Fatal("non-nginx executable was accepted")
	}
	if _, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 0, Executable: bin, Args: []string{bin}}); ok {
		t.Fatal("missing live PID was accepted")
	}
}

func TestNginxDiscoveryDoesNotSearchIdleInstallations(t *testing.T) {
	// The discovery entry point enumerates live processes only; the process
	// constructor never looks for executable files on disk.
	base := t.TempDir()
	bin := filepath.Join(base, "nginx")
	if err := os.WriteFile(bin, []byte("installed but stopped"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := nginxDiscoveryFromProcess(runningNginxProcess{Executable: bin}); ok {
		t.Fatal("an installation without a running PID was listed")
	}
}
