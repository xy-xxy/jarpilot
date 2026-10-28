package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDialRebootPermissionPersistenceAndMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dial_agents.json")
	old := "127.0.0.1:1"
	if err := os.WriteFile(path, []byte(`[`+`"`+old+`"`+`]`), 0600); err != nil {
		t.Fatal(err)
	}
	d := NewDialer(nil, "", path, nil)
	if d.AllowsReboot(old) {
		t.Fatal("legacy endpoint should default to reboot disabled")
	}
	if err := d.SetRebootAllowed(old, true); err != nil {
		t.Fatal(err)
	}
	if !d.AllowsReboot(old) {
		t.Fatal("reboot toggle was not applied")
	}
	next, err := d.SwitchLegacy(old)
	if err != nil {
		t.Fatal(err)
	}
	if !d.AllowsReboot(next) || d.AllowsReboot(old) {
		t.Fatal("reboot toggle was not moved with the endpoint")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records []dialRecord
	if err := json.Unmarshal(data, &records); err != nil || len(records) != 1 || records[0].Endpoint != next || !records[0].AllowReboot {
		t.Fatalf("unexpected saved dial records: %s (%v)", data, err)
	}
	if err := d.Remove(next); err != nil {
		t.Fatal(err)
	}
	if d.AllowsReboot(next) {
		t.Fatal("removed endpoint still allows reboot")
	}
}

func TestDialRebootToggleRollsBackOnSaveError(t *testing.T) {
	d := &Dialer{
		path:          filepath.Join(t.TempDir(), "missing", "dial_agents.json"),
		eps:           map[string]chan struct{}{"127.0.0.1:1": make(chan struct{})},
		rebootAllowed: map[string]bool{},
	}
	if err := d.SetRebootAllowed("127.0.0.1:1", true); err == nil {
		t.Fatal("expected save error")
	}
	if d.AllowsReboot("127.0.0.1:1") {
		t.Fatal("failed save must not grant reboot permission")
	}
}
