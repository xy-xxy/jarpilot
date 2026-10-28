package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func TestCreateFolderAndMoveServiceFile(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	root := filepath.Dir(spec.JarPath)
	if _, err := c.CreateServiceDir("app", "configs"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateServiceDir("app", "configs/archive"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "application.yml"), []byte("config"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := c.MoveServiceFile("app", proto.MoveFilePayload{Path: "application.yml", Destination: "configs/archive"})
	if err != nil || out["path"] != "configs/archive/application.yml" {
		t.Fatalf("move result=%v err=%v", out, err)
	}
	if _, err := os.Stat(filepath.Join(root, "application.yml")); !os.IsNotExist(err) {
		t.Fatalf("source remained after move: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "configs", "archive", "application.yml"))
	if err != nil || string(data) != "config" {
		t.Fatalf("moved contents=%q err=%v", data, err)
	}
	if _, err := c.MoveServiceFile("app", proto.MoveFilePayload{Path: "configs/archive/application.yml"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "application.yml")); err != nil {
		t.Fatalf("move back to root failed: %v", err)
	}
	createPayload, _ := json.Marshal(proto.FilePathPayload{Path: "from-rpc"})
	if _, err := c.handle(&proto.Message{Action: proto.ActionCreateDir, Name: "app", Payload: createPayload}); err != nil {
		t.Fatalf("create directory action failed: %v", err)
	}
	movePayload, _ := json.Marshal(proto.MoveFilePayload{Path: "application.yml", Destination: "from-rpc"})
	if _, err := c.handle(&proto.Message{Action: proto.ActionMoveFile, Name: "app", Payload: movePayload}); err != nil {
		t.Fatalf("move file action failed: %v", err)
	}
}

func TestServiceFileManageRejectsUnsafePathsAndOverwrite(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	root := filepath.Dir(spec.JarPath)
	outside := t.TempDir()
	makePathTestSymlink(t, outside, filepath.Join(root, "outside-link"))
	for _, path := range []string{"../escape", "outside-link/escape", "missing/child", "app.jar", "CON", "a\\b"} {
		if _, err := c.CreateServiceDir("app", path); err == nil {
			t.Errorf("created unsafe or invalid folder %q", path)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "move.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "target", "move.txt"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []proto.MoveFilePayload{
		{Path: "app.jar", Destination: "target"},
		{Path: "target", Destination: ""},
		{Path: "move.txt", Destination: "target"},
		{Path: "move.txt", Destination: "outside-link"},
		{Path: "move.txt", Destination: "../escape"},
		{Path: "../escape", Destination: "target"},
		{Path: "move.txt", Destination: "missing"},
	} {
		if _, err := c.MoveServiceFile("app", p); err == nil {
			t.Errorf("unsafe move accepted: %+v", p)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "target", "move.txt"))
	if err != nil || string(data) != "existing" {
		t.Fatalf("existing destination was changed: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "escape")); !os.IsNotExist(err) {
		t.Fatalf("outside path was created: %v", err)
	}
}
