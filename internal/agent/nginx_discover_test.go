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
	if !ok || got.Type != "nginx" || got.PID != 123 || got.Bin != bin || got.Prefix != base || got.ConfDir != filepath.Dir(conf) || got.ConfFile != conf {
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

func TestCrestDiscoveryUsesRunningPIDAndExplicitConfig(t *testing.T) {
	base := t.TempDir()
	bin := filepath.Join(base, "crest")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	conf := filepath.Join(base, "custom.conf")
	got, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 456, Executable: bin, Args: []string{bin, "-c", conf}})
	if !ok || got.Type != "crest" || got.PID != 456 || got.Bin != bin || got.ConfFile != conf || got.ConfDir != base || got.Prefix != "" {
		t.Fatalf("Crest discovery: %+v, %v", got, ok)
	}
	if _, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 0, Executable: bin, Args: []string{bin}}); ok {
		t.Fatal("stopped Crest was listed")
	}
	if _, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 457, Executable: filepath.Join(base, "not-crest"), Args: []string{bin}}); ok {
		t.Fatal("unrelated binary was listed")
	}
	if err := os.WriteFile(filepath.Join(base, "crest.yml"), []byte("server: {}"), 0o600); err != nil {
		t.Fatal(err)
	}
	defaulted, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 458, Executable: bin, Args: []string{bin}})
	if !ok || defaulted.ConfFile != filepath.Join(base, "crest.yml") {
		t.Fatalf("existing Crest default config missed: %+v", defaulted)
	}
	relative, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 459, Executable: bin, Args: []string{bin, "-c", "relative.yml"}})
	if !ok || relative.ConfFile != "" {
		t.Fatalf("relative Crest config was guessed: %+v", relative)
	}
	resolved, ok := nginxDiscoveryFromProcess(runningNginxProcess{PID: 460, Executable: bin, Args: []string{bin, "-c", "relative.yml"}, WorkDir: base})
	if !ok || resolved.ConfFile != filepath.Join(base, "relative.yml") {
		t.Fatalf("Crest relative config did not use process cwd: %+v", resolved)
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
