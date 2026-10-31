package server

import (
	"path/filepath"
	"testing"
)

func TestDialerReconnectKeepsSavedAddressAndPermissions(t *testing.T) {
	ep := "127.0.0.1:1"
	d := NewDialer(nil, "token", filepath.Join(t.TempDir(), "dial.json"), nil)
	if err := d.Add(ep); err != nil {
		t.Fatal(err)
	}
	if err := d.SetRebootAllowed(ep, true); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	before := d.eps[ep]
	d.mu.Unlock()
	if err := d.Reconnect(ep); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	after := d.eps[ep]
	d.mu.Unlock()
	if before == after {
		t.Fatal("old dial session was reused")
	}
	select {
	case <-before:
	default:
		t.Fatal("old dial session was not stopped")
	}
	if !d.AllowsReboot(ep) || len(d.List()) != 1 || d.List()[0] != ep {
		t.Fatal("reconnect changed saved address or permissions")
	}
	if err := d.Reconnect("127.0.0.1:2"); err == nil {
		t.Fatal("unknown endpoint reconnected")
	}
	if err := d.Remove(ep); err != nil {
		t.Fatal(err)
	}
}
