package server

import (
	"path/filepath"
	"testing"
)

func TestAccountRoleChangePersistsAndProtectsLastAdmin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	store, err := openAccounts(path, &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.create("worker", "operator", "worker-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := store.setRole("admin", "manager"); err == nil {
		t.Fatal("last admin was demoted")
	}
	if err := store.setRole("worker", "invalid"); err == nil {
		t.Fatal("invalid role was accepted")
	}
	originalPath := store.path
	store.path = filepath.Join(t.TempDir(), "missing", "users.json")
	if err := store.setRole("worker", "developer"); err == nil {
		t.Fatal("role changed despite persistence failure")
	}
	store.path = originalPath
	if worker, ok := store.authenticate("worker", "worker-password-123"); !ok || worker.Role != "operator" {
		t.Fatal("failed save changed role in memory")
	}
	if err := store.setRole("worker", "developer"); err != nil {
		t.Fatal(err)
	}
	loaded, err := openAccounts(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	worker, ok := loaded.authenticate("worker", "worker-password-123")
	if !ok || worker.Role != "developer" {
		t.Fatalf("role or password lost after reload: %#v %v", worker, ok)
	}
	if err := loaded.create("secondadmin", "admin", "second-admin-password"); err != nil {
		t.Fatal(err)
	}
	if err := loaded.setRole("admin", "manager"); err != nil {
		t.Fatal(err)
	}
	admin, ok := loaded.authenticate("admin", "initial-admin-password")
	if !ok || admin.Role != "manager" {
		t.Fatalf("self demotion did not retain password: %#v %v", admin, ok)
	}
}
