package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAgentUpgradeSystemdMigration(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "unit.d")
	var calls [][]string
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("command missing deadline")
		}
		calls = append(calls, append([]string{name}, args...))
		if len(calls) == 1 {
			return []byte("control-group\n"), nil
		}
		return []byte("process\n"), nil
	}
	if err := ensureAgentSystemdPreserve(dir, run); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "99-jarpilot-preserve-children.conf"))
	if err != nil || string(data) != agentPreserveDropIn {
		t.Fatalf("drop-in = %q, %v", data, err)
	}
	if len(calls) != 3 || !reflect.DeepEqual(calls[1], []string{"systemctl", "daemon-reload"}) {
		t.Fatalf("migration commands = %v", calls)
	}
	for _, call := range calls {
		for _, arg := range call {
			if arg == "stop" || arg == "restart" || arg == "kill" {
				t.Fatalf("preflight tried to interrupt business: %v", call)
			}
		}
	}
}

func TestAgentUpgradeSystemdFailsClosed(t *testing.T) {
	for _, failAt := range []int{1, 2, 3, 0} {
		t.Run(fmt.Sprint(failAt), func(t *testing.T) {
			calls := 0
			err := ensureAgentSystemdPreserve(filepath.Join(t.TempDir(), "unit.d"), func(context.Context, string, ...string) ([]byte, error) {
				calls++
				if calls == failAt {
					return nil, fmt.Errorf("command failed")
				}
				return []byte("control-group"), nil
			})
			if err == nil {
				t.Fatal("upgrade allowed without confirmed KillMode=process")
			}
		})
	}
}

func TestAgentUpgradeSystemdAlreadySafe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "untouched")
	if err := ensureAgentSystemdPreserve(dir, func(context.Context, string, ...string) ([]byte, error) {
		return []byte("process"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("already safe service was modified")
	}
}

const oldAgentPID = 100

// fakeSystemd answers each state query with the next line of its script and
// keeps repeating the last one, which is all the helper gets to see of systemd.
type fakeSystemd struct {
	t        *testing.T
	states   []string
	failing  map[string]error
	commands []string
}

func (f *fakeSystemd) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		f.t.Fatal("command missing deadline")
	}
	command := strings.Join(append([]string{name}, args...), " ")
	if !strings.HasPrefix(command, "systemctl show ") {
		f.commands = append(f.commands, command)
		return nil, f.failing[command]
	}
	state := strings.Fields(f.states[0])
	if len(f.states) > 1 {
		f.states = f.states[1:]
	}
	// systemctl prints the properties in its own order.
	return []byte(fmt.Sprintf("RestartUSec=%s\nMainPID=%s\nActiveState=%s\nSubState=%s\n",
		strings.ReplaceAll(state[3], "_", " "), state[2], state[0], state[1])), nil
}

func (f *fakeSystemd) restart(handedOff time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	return restartAgentSystemd(ctx, "/opt/Agent app/helper", "/data/agent & config", oldAgentPID, handedOff, f.run, time.Millisecond)
}

func TestAgentUpgradeSystemdRestart(t *testing.T) {
	const restart, start = "systemctl restart jarpilot-agent.service", "/opt/Agent app/helper start --data-dir /data/agent & config"
	for name, tt := range map[string]struct {
		states  []string
		elapsed time.Duration
		failing map[string]error
		want    []string
		wantErr string
	}{
		"skips the installed two minute delay": {
			states: []string{"activating auto-restart 0 2min", "active running 200 2min"}, want: []string{restart}},
		"old process not noticed yet": {
			states: []string{"active running 100 2min", "deactivating stop 100 2min", "activating auto-restart 0 1min_30s", "active running 200 1min_30s"}, want: []string{restart}},
		"already restarted": {states: []string{"active running 200 2min"}},
		// Restarting in these two cases could hit the Agent systemd just started
		// and stop the business processes with it.
		"short delay runs out by itself": {
			states: []string{"activating auto-restart 0 5s", "activating auto-restart-queued 0 5s", "active running 200 5s"}},
		"timer about to fire": {
			states: []string{"activating auto-restart 0 2min", "active running 200 2min"}, elapsed: 100 * time.Second},
		"unknown delay":       {states: []string{"activating auto-restart 0 soon", "active running 200 soon"}},
		"stopped unit":        {states: []string{"inactive dead 0 2min", "active running 200 2min"}, want: []string{start}},
		"failed unit":         {states: []string{"failed failed 0 2min", "active running 200 2min"}, want: []string{start}},
		"new Agent crashes":   {states: []string{"activating auto-restart 0 2min"}, want: []string{restart}, wantErr: "随即退出"},
		"restart job refused": {states: []string{"activating auto-restart 0 2min"}, failing: map[string]error{restart: errors.New("bus gone")}, want: []string{restart}, wantErr: "bus gone"},
		"never comes back":    {states: []string{"activating auto-restart 0 5s"}, wantErr: "等待 systemd"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeSystemd{t: t, states: tt.states, failing: tt.failing}
			err := f.restart(time.Now().Add(-tt.elapsed))
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if !reflect.DeepEqual(f.commands, tt.want) {
				t.Fatalf("commands = %q, want %q", f.commands, tt.want)
			}
		})
	}
}

func TestAgentUpgradeSystemdRestartNeedsState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	for _, output := range []string{"", "MainPID=200\n"} {
		err := restartAgentSystemd(ctx, "helper", "data", oldAgentPID, time.Now(), func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "systemctl" || args[0] != "show" {
				t.Fatalf("acted on an unknown state: %s %v", name, args)
			}
			return []byte(output), nil
		}, time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v", err)
		}
	}
}

func TestParseSystemdSpan(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"2min": 2 * time.Minute, "1min 30s": 90 * time.Second, "100ms": 100 * time.Millisecond, "1.500s": 1500 * time.Millisecond,
		"1h 1us": time.Hour + time.Microsecond, "1w 1d": 8 * 24 * time.Hour, "infinity": math.MaxInt64,
		"": 0, "0": 0, "120": 0, "min": 0, "5 min": 0, "1.2.3s": 0, "3parsecs": 0, "9999999y": 0,
	} {
		if got := parseSystemdSpan(value); got != want {
			t.Errorf("parseSystemdSpan(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestAgentUpgradeSystemdHelperArgs(t *testing.T) {
	got := agentSystemdHelperArgs("jarpilot-agent-upgrade-1", "/opt/Agent app/helper", []string{"_restart-agent", "--data-dir", "/data & config"})
	want := []string{"--unit=jarpilot-agent-upgrade-1", "/opt/Agent app/helper", "_restart-agent", "--data-dir", "/data & config"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("systemd-run arguments = %q", got)
	}
}
