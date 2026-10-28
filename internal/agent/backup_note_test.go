package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestJarBackupNotePersistsCanChangeAndIsDeletedWithArchive(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	file, err := c.backupJar("app", spec.JarPath, "  发布前稳定版  ")
	if err != nil {
		t.Fatal(err)
	}
	listed, err := c.ListBackups("app")
	if err != nil || len(listed) != 1 || listed[0].Note != "发布前稳定版" {
		t.Fatalf("saved note not listed: %#v %v", listed, err)
	}
	if _, err := c.SetBackupNote("app", proto.BackupNotePayload{File: file, Note: "人工验收通过"}); err != nil {
		t.Fatal(err)
	}
	listed, err = c.ListBackups("app")
	if err != nil || listed[0].Note != "人工验收通过" {
		t.Fatalf("edited note not listed: %#v %v", listed, err)
	}
	if _, err := c.SetBackupNote("app", proto.BackupNotePayload{File: file, Note: strings.Repeat("中", 501)}); err == nil {
		t.Fatal("accepted oversized note")
	}
	if _, err := c.SetBackupNote("app", proto.BackupNotePayload{File: "../" + file, Note: "unsafe"}); err == nil {
		t.Fatal("accepted escaped backup name")
	}
	if _, err := c.DeleteBackup("app", proto.DeleteBackupPayload{File: file}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(backupNotePath(c.serviceBackupDir("app"), file)); !os.IsNotExist(err) {
		t.Fatalf("deleted backup left note sidecar: %v", err)
	}
}

func TestWebBackupNoteFollowsArchiveAndCanBeCleared(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "old")
	c := testConnector(t, testSpec(t, root))
	prepared, err := c.PrepareWebBackup("app", "web:0", "  改版前首页  ")
	if err != nil {
		t.Fatal(err)
	}
	backup := prepared["backup"].(*webBackupInfo)
	if backup.Note != "改版前首页" {
		t.Fatalf("receipt note = %q", backup.Note)
	}
	listed := webTestBackups(t, c, "app", "web:0")
	if len(listed) != 1 || listed[0].Note != backup.Note {
		t.Fatalf("listed web note = %#v", listed)
	}
	if _, err := c.SetBackupNote("app", proto.BackupNotePayload{Scope: "web:0", File: backup.File, ExpectedPath: backup.Path, Note: ""}); err != nil {
		t.Fatal(err)
	}
	if got := webTestBackups(t, c, "app", "web:0")[0].Note; got != "" {
		t.Fatalf("clear note left %q", got)
	}
	if _, err := c.SetBackupNote("app", proto.BackupNotePayload{Scope: "web:0", File: backup.File, ExpectedPath: filepath.Join(t.TempDir(), backup.File), Note: "wrong"}); err == nil {
		t.Fatal("accepted stale backup path")
	}
}

func TestDirectWebUploadCanLabelItsAutomaticBackup(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "old")
	c := testConnector(t, testSpec(t, root))
	p := webTestPut("index.html", "")
	p.Note = "直接上传前的版本"
	if _, err := c.PutFile("app", p, webTestUpload([]byte("new"))); err != nil {
		t.Fatal(err)
	}
	listed := webTestBackups(t, c, "app", "web:0")
	if len(listed) != 1 || listed[0].Note != p.Note {
		t.Fatalf("direct web backup note = %#v", listed)
	}
}

func TestInvalidJarBackupNoteFailsBeforeDeployment(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	if _, err := c.UpdateJar("app", proto.UpdateJarPayload{Note: strings.Repeat("x", 501)}); err == nil {
		t.Fatal("oversized note reached deployment")
	}
	if data, err := os.ReadFile(spec.JarPath); err != nil || string(data) != "jar" {
		t.Fatalf("invalid note changed JAR: %q %v", data, err)
	}
}
