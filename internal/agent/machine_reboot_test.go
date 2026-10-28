package agent

import (
	"os"
	"reflect"
	"testing"
)

func TestMachineRebootCommandSchedulesWithoutImmediatePoweroff(t *testing.T) {
	for _, tc := range []struct {
		os, name string
		args     []string
	}{
		{"windows", "shutdown.exe", []string{"/r", "/t", "0", "/c", "JarPilot planned reboot"}},
		{"linux", "shutdown", []string{"-r", "now"}},
		{"darwin", "shutdown", []string{"-r", "now"}},
	} {
		name, args, err := machineRebootCommand(tc.os)
		if err != nil || name != tc.name || !reflect.DeepEqual(args, tc.args) {
			t.Fatalf("%s: command=%q args=%v err=%v", tc.os, name, args, err)
		}
	}
	if _, _, err := machineRebootCommand("plan9"); err == nil {
		t.Fatal("unsupported OS was accepted")
	}
}

func TestMachineRebootPlanCanBeRestoredAndCancelled(t *testing.T) {
	dir := t.TempDir()
	executed := 0
	first := &Connector{paths: NewPaths(dir), rebootExec: func() error { executed++; return nil }}
	status, err := first.scheduleMachineReboot()
	if err != nil || !status.Scheduled || status.SecondsRemaining < 1 {
		t.Fatalf("schedule status=%+v err=%v", status, err)
	}
	if _, err := os.Stat(first.machineRebootPath()); err != nil {
		t.Fatal(err)
	}
	first.pauseMachineReboot()
	restarted := &Connector{paths: NewPaths(dir), rebootExec: func() error { executed++; return nil }}
	restarted.restoreMachineReboot()
	if got := restarted.machineRebootStatus(); !got.Scheduled {
		t.Fatalf("pending reboot was not restored: %+v", got)
	}
	if got, err := restarted.cancelMachineReboot(); err != nil || got.Scheduled {
		t.Fatalf("cancel status=%+v err=%v", got, err)
	}
	restarted.fireMachineReboot()
	if executed != 0 {
		t.Fatal("cancelled reboot still executed")
	}
	if _, err := os.Stat(first.machineRebootPath()); !os.IsNotExist(err) {
		t.Fatalf("cancel did not remove plan: %v", err)
	}
	if _, err := restarted.cancelMachineReboot(); err == nil {
		t.Fatal("double cancellation was accepted")
	}
}

func TestMachineRebootFiresOnlyOnce(t *testing.T) {
	dir := t.TempDir()
	executed := 0
	c := &Connector{paths: NewPaths(dir), rebootExec: func() error { executed++; return nil }}
	if _, err := c.scheduleMachineReboot(); err != nil {
		t.Fatal(err)
	}
	c.fireMachineReboot()
	c.fireMachineReboot()
	if executed != 1 || c.machineRebootStatus().Scheduled {
		t.Fatalf("reboot fired %d times, status=%+v", executed, c.machineRebootStatus())
	}
	if _, err := os.Stat(c.machineRebootPath()); !os.IsNotExist(err) {
		t.Fatalf("fired plan was not removed: %v", err)
	}
}
