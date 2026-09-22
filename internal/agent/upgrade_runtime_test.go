package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/kardianos/service"
)

func TestAgentUpgradeParentIdentity(t *testing.T) {
	for _, tt := range []struct {
		name, got string
		err       error
		wantError bool
	}{
		{"exited", "", os.ErrNotExist, false},
		{"reused PID", "different-process", nil, false},
		{"permission failure", "", os.ErrPermission, true},
		{"still running", "old-process", nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
			defer cancel()
			err := waitAgentUpgradeParent(ctx, 1234, "old-process", func(pid int) (string, error) {
				if pid != 1234 {
					t.Fatalf("wrong PID: %d", pid)
				}
				return tt.got, tt.err
			})
			if (err != nil) != tt.wantError {
				t.Fatalf("wait error = %v", err)
			}
		})
	}
}

func TestAgentUpgradeHelperPaths(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agent.bin")
	helper := exe + ".upgrade-helper-" + strings.Repeat("a", 32)
	for _, path := range []string{exe, helper} {
		if err := os.WriteFile(path, []byte("binary"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateAgentUpgradePaths(helper, exe, dir); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][3]string{
		{helper, exe, "relative"}, {exe, exe, dir},
		{filepath.Join(t.TempDir(), filepath.Base(helper)), exe, dir},
		{exe + ".upgrade-helper-abc", exe, dir},
	} {
		if err := validateAgentUpgradePaths(paths[0], paths[1], paths[2]); err == nil {
			t.Fatalf("accepted unsafe helper paths: %v", paths)
		}
	}
	if err := RunAgentUpgradeHelper(exe, dir, 1234, "foreground"); err == nil {
		t.Fatal("accepted missing parent identity")
	}
}

func TestAgentUpgradeReadyMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper.ready")
	if err := writeAgentUpgradeMarker(path, "parent-identity"); err != nil {
		t.Fatal(err)
	}
	if err := waitAgentUpgradeMarker(context.Background(), path, "parent-identity"); err != nil {
		t.Fatal(err)
	}
	if err := writeAgentUpgradeMarker(path, "other"); err == nil {
		t.Fatal("overwrote an existing helper marker")
	}
	if err := waitAgentUpgradeMarker(context.Background(), path, "other"); err == nil {
		t.Fatal("accepted a different helper marker")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitAgentUpgradeMarker(ctx, path+".missing", "parent"); !errors.Is(err, context.Canceled) {
		t.Fatalf("missing marker should respect cancellation: %v", err)
	}
}

func TestAgentUpgradeServiceStartArguments(t *testing.T) {
	var calls int
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		if name != "/opt/Agent app/helper" || !reflect.DeepEqual(args, []string{"start", "--data-dir", "/data/agent & config"}) {
			t.Fatalf("arguments were changed or sent through a shell: %s %v", name, args)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("service start has no deadline")
		}
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := restartAgentUpgradeService(ctx, "/opt/Agent app/helper", "/data/agent & config", run, func(context.Context) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("start calls = %d", calls)
	}
	if err := restartAgentUpgradeService(ctx, "helper", "data", run, func(context.Context) bool { return true }); err != nil || calls != 1 {
		t.Fatalf("already restarted service was started again: %v, %d", err, calls)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if err := restartAgentUpgradeService(ctx, "helper", "data", func(context.Context, string, ...string) ([]byte, error) {
		return nil, context.Canceled
	}, func(context.Context) bool { return false }); !errors.Is(err, context.Canceled) {
		t.Fatalf("service retry ignored cancellation: %v", err)
	}
}

func TestAgentUpgradeForegroundEnvironment(t *testing.T) {
	env := []string{"PATH=/bin", "JARPILOT_AGENT_LAUNCH_MODE=service", "jarpilot_agent_launch_mode=old", "OTHER=value"}
	got := agentUpgradeEnvironment(env, true)
	want := []string{"PATH=/bin", "OTHER=value", "JARPILOT_AGENT_LAUNCH_MODE=foreground"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("environment = %v", got)
	}
	if !reflect.DeepEqual(agentUpgradeEnvironment(env, false), want[:2]) {
		t.Fatal("helper retained a stale foreground override")
	}
	t.Setenv("JARPILOT_AGENT_LAUNCH_MODE", "foreground")
	if got := agentUpgradeMode(); got != "foreground" {
		t.Fatalf("foreground override ignored: %s", got)
	}
}

func TestAgentUpgradePreserveTemplates(t *testing.T) {
	data := struct {
		*service.Config
		Path, ReloadSignal, PIDFile, Restart, SuccessExitStatus, LogDirectory string
		StandardOutPath, StandardErrorPath                                    string
		KeepAlive, RunAtLoad, SessionCreate, LogOutput, HasOutputFileSupport  bool
		LimitNOFILE                                                           int
	}{Config: &service.Config{Name: "jarpilot-agent", Description: "Agent", Arguments: []string{"run", "--data-dir", "/data with spaces"}, EnvVars: map[string]string{"APP": "value"}},
		Path: "/opt/agent.bin", Restart: "always", KeepAlive: true, LimitNOFILE: 65536}
	functions := template.FuncMap{
		"cmd":       func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` },
		"cmdEscape": func(s string) string { return strings.ReplaceAll(s, " ", `\x20`) },
		"bool": func(v bool) string {
			if v {
				return "true"
			}
			return "false"
		},
	}
	for name, source := range map[string]string{"systemd": agentPreserveSystemdTemplate, "launchd": agentPreserveLaunchdTemplate} {
		t.Run(name, func(t *testing.T) {
			tmpl, err := template.New(name).Funcs(functions).Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			if err := tmpl.Execute(&output, data); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"jarpilot-agent", "/opt/agent.bin", "--data-dir", "/data with spaces", "APP", "value"} {
				if !strings.Contains(output.String(), field) {
					t.Errorf("template dropped %q", field)
				}
			}
			if name == "systemd" && !strings.Contains(output.String(), "KillMode=process") {
				t.Error("systemd template would kill child processes")
			}
			if name == "launchd" && !strings.Contains(output.String(), "<key>AbandonProcessGroup</key>\n\t<true/>") {
				t.Error("launchd template would kill child processes")
			}
		})
	}
}
