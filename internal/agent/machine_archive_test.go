package agent

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestMachineFolderArchiveAndCleanup(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "app")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(folder, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "config.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Connector{paths: NewPaths(root)}
	result, err := c.CreateMachineArchive(folder)
	if err != nil {
		t.Fatal(err)
	}
	archive := result["path"].(string)
	reader, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, file := range reader.File {
		names[file.Name] = true
	}
	_ = reader.Close()
	if !names["config.txt"] || !names["empty/"] {
		t.Fatalf("archive contents: %v", names)
	}
	if err := c.DeleteMachineArchive(filepath.Join(folder, "config.txt")); err == nil {
		t.Fatal("arbitrary file delete accepted")
	}
	if err := c.DeleteMachineArchive(archive); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatalf("archive remained: %v", err)
	}
}

func TestMachineFolderArchiveRejectsSymlinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "app")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	c := &Connector{paths: NewPaths(root)}
	if _, err := c.CreateMachineArchive(folder); err == nil {
		t.Fatal("symlink archived")
	}
}
