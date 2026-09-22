package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
