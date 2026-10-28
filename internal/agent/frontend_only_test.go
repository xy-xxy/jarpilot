package agent

import (
	"os"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func TestFrontendOnlySiteHasFilesAndBackupsWithoutProcess(t *testing.T) {
	root := t.TempDir()
	spec := &ServiceSpec{Name: "site-ui", FrontendOnly: true, WorkDir: root, WebDirs: []string{root}}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	c := testConnector(t, spec)
	sup, err := c.mgr.Get(spec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !sup.Status().FrontendOnly || sup.Start() == nil {
		t.Fatal("frontend site can be started as a process")
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("site"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := c.ListFileTree(spec.Name, proto.FilePathPayload{Scope: "web:0", Tree: true})
	if err != nil || len(out["files"].([]proto.FileInfo)) != 1 {
		t.Fatalf("frontend tree unavailable: %#v %v", out, err)
	}
	if _, err := c.PrepareWebBackup(spec.Name, "web:0"); err != nil {
		t.Fatalf("frontend backup unavailable: %v", err)
	}
	for _, bad := range []ServiceSpec{
		{Name: "x", FrontendOnly: true},
		{Name: "x", FrontendOnly: true, WebDirs: []string{root}, JarPath: filepath.Join(root, "app.jar")},
		{Name: "x", FrontendOnly: true, WebDirs: []string{root}, Exec: []string{"true"}},
		{Name: "x", FrontendOnly: true, WebDirs: []string{root}, AutoStart: true},
		{Name: "x", FrontendOnly: true, WebDirs: []string{"relative"}},
		{Name: "x", FrontendOnly: true, WebDirs: []string{string(os.PathSeparator)}},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("invalid frontend-only spec accepted: %+v", bad)
		}
	}
}
