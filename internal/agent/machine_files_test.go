package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func TestMachineFileTreeUploadAndOperations(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &Connector{}
	folder := filepath.Join(root, "config")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	contents := []byte("server.port=8080\n")
	path := filepath.Join(folder, "application.properties")
	sum := sha256.Sum256(contents)
	payload := proto.PutFilePayload{FileID: "0123456789abcdef.bin", TransferID: "transfer", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(contents)), Path: path}
	download := func(_, dst, _ string, _ int64, _ string) error { return os.WriteFile(dst, contents, 0o600) }
	if _, err := c.PutMachineFile(payload, download); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PutMachineFile(payload, download); err == nil {
		t.Fatal("existing file overwritten without explicit replacement")
	}
	listed, err := c.MachineFiles(proto.MachineFilePayload{Op: "list", Path: folder})
	if err != nil {
		t.Fatal(err)
	}
	files := listed["files"].([]proto.FileInfo)
	if len(files) != 1 || files[0].Name != "application.properties" || !files[0].Editable {
		t.Fatalf("file tree: %+v", files)
	}
	read, err := c.MachineFiles(proto.MachineFilePayload{Op: "read", Path: path})
	if err != nil || read["content"] != string(contents) {
		t.Fatalf("read: %+v %v", read, err)
	}
	chunk, err := c.MachineFileChunk(proto.FileChunkPayload{Path: path, Limit: 1024})
	if err != nil || string(chunk.Data) != string(contents) || chunk.Revision == "" {
		t.Fatalf("chunk: %+v %v", chunk, err)
	}
	if _, err := c.MachineFileChunk(proto.FileChunkPayload{Path: path, Limit: 1024, Revision: "old"}); err == nil {
		t.Fatal("changed download accepted")
	}
	payload.Replace = true
	contents = []byte("server.port=9090\n")
	if _, err := c.PutMachineFile(payload, download); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil || string(backup) != "server.port=8080\n" {
		t.Fatalf("backup: %q %v", backup, err)
	}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "rename", Path: path, NewName: "renamed.properties"}); err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(folder, "renamed.properties")
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "delete", Path: renamed}); err == nil {
		t.Fatal("file deleted without exact confirmation")
	}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "delete", Path: renamed, ConfirmPath: renamed}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(renamed); !os.IsNotExist(err) {
		t.Fatalf("delete left file: %v", err)
	}
}

func TestMachineFilePathRejectsSymlinkEscape(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	c := &Connector{}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "list", Path: filepath.Join(root, "escape")}); err == nil {
		t.Fatal("listed symlink target")
	}
	p := proto.PutFilePayload{Path: filepath.Join(root, "escape", "new.txt"), TransferID: "transfer"}
	if _, err := c.PutMachineFile(p, func(_, _, _ string, _ int64, _ string) error { t.Fatal("download started through symlink"); return nil }); err == nil {
		t.Fatal("uploaded through symlink")
	}
	target := filepath.Join(root, "config.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "victim"), target+".bak"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "write", Path: target, Content: "new"}); err == nil {
		t.Fatal("editor followed backup symlink")
	}
	if _, err := c.PutMachineFile(proto.PutFilePayload{Path: target, Replace: true, TransferID: "transfer"}, func(_, dst, _ string, _ int64, _ string) error { return os.WriteFile(dst, []byte("new"), 0o600) }); err == nil {
		t.Fatal("upload followed backup symlink")
	}
}

func TestMachineFileMoveAndFolderOperations(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(root, "source")
	dstDir := filepath.Join(root, "destination")
	if err := os.Mkdir(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(srcDir, "item.txt")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Connector{}
	moved, err := c.MachineFiles(proto.MachineFilePayload{Op: "move", Path: src, Destination: dstDir})
	if err != nil || moved["path"] != filepath.Join(dstDir, "item.txt") {
		t.Fatalf("move: %+v %v", moved, err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("source remained: %v", err)
	}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "rename-dir", Path: srcDir, NewName: "renamed"}); err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(root, "renamed")
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "delete-dir", Path: renamed}); err == nil {
		t.Fatal("folder deleted without exact confirmation")
	}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "delete-dir", Path: renamed, ConfirmPath: renamed}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(renamed); !os.IsNotExist(err) {
		t.Fatalf("folder remained: %v", err)
	}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "delete-dir", Path: string(os.PathSeparator), ConfirmPath: string(os.PathSeparator)}); err == nil {
		t.Fatal("filesystem root deletion accepted")
	}
}

func TestMachineFileMkdir(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &Connector{}
	made, err := c.MachineFiles(proto.MachineFilePayload{Op: "mkdir", Path: root, NewName: "logs"})
	if err != nil || made["path"] != filepath.Join(root, "logs") {
		t.Fatalf("mkdir: %+v %v", made, err)
	}
	if info, err := os.Stat(filepath.Join(root, "logs")); err != nil || !info.IsDir() {
		t.Fatalf("folder not created: %v", err)
	}
	if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "mkdir", Path: root, NewName: "logs"}); err == nil {
		t.Fatal("existing folder created again")
	}
	file := filepath.Join(root, "app.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []proto.MachineFilePayload{
		{Op: "mkdir", Path: root, NewName: "../escape"},
		{Op: "mkdir", Path: root, NewName: `a\b`},
		{Op: "mkdir", Path: root, NewName: "a/b"},
		{Op: "mkdir", Path: root, NewName: ""},
		{Op: "mkdir", Path: root, NewName: "NUL"},
		{Op: "mkdir", Path: file, NewName: "inside-a-file"},
		{Op: "mkdir", Path: filepath.Join(root, "missing"), NewName: "x"},
		{Op: "mkdir", Path: "relative", NewName: "x"},
	} {
		if _, err := c.MachineFiles(bad); err == nil {
			t.Fatalf("mkdir accepted %+v", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape")); !os.IsNotExist(err) {
		t.Fatal("folder created outside the chosen directory")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "logs"), link); err == nil {
		if _, err := c.MachineFiles(proto.MachineFilePayload{Op: "mkdir", Path: link, NewName: "x"}); err == nil {
			t.Fatal("mkdir followed a symbolic link")
		}
	}
}
