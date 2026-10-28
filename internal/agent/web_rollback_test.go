package agent

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestWebRollbackRejectsLinkAndDuplicateEntries(t *testing.T) {
	for _, kind := range []string{"symlink", "duplicate"} {
		t.Run(kind, func(t *testing.T) {
			var data bytes.Buffer
			writer := zip.NewWriter(&data)
			if kind == "symlink" {
				header := &zip.FileHeader{Name: "assets/link"}
				header.SetMode(os.ModeSymlink | 0o777)
				if _, err := writer.CreateHeader(header); err != nil {
					t.Fatal(err)
				}
			} else {
				for i := 0; i < 2; i++ {
					entry, err := writer.Create("index.html")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := entry.Write([]byte("content")); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			archive, err := zip.NewReader(bytes.NewReader(data.Bytes()), int64(data.Len()))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := extractWebRollbackZip(archive, t.TempDir()); err == nil {
				t.Fatal("unsafe ZIP entries were accepted")
			}
		})
	}
}

func TestWebRollbackRestoresWholeTreeAndSnapshotsCurrent(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "old homepage")
	webTestWrite(t, root, "assets/old.js", "old script")
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := testConnector(t, testSpec(t, root))
	prepared, err := c.PrepareWebBackup("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	selected := prepared["backup"].(*webBackupInfo)
	if err := os.RemoveAll(filepath.Join(root, "assets")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "empty")); err != nil {
		t.Fatal(err)
	}
	webTestWrite(t, root, "index.html", "new homepage")
	webTestWrite(t, root, "new.txt", "new file")
	out, err := c.RollbackWebDir("app", proto.WebRollbackPayload{Scope: "web:0", File: selected.File, ExpectedPath: selected.Path, Note: "回滚前当前版"})
	if err != nil || out["restored"] != selected.File || out["files"] != 2 {
		t.Fatalf("rollback result=%+v err=%v", out, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "index.html")); err != nil || string(data) != "old homepage" {
		t.Fatalf("homepage was not restored: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "assets", "old.js")); err != nil || string(data) != "old script" {
		t.Fatalf("nested file was not restored: %q %v", data, err)
	}
	if info, err := os.Stat(filepath.Join(root, "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory was not restored: %v %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("post-backup file remained: %v", err)
	}
	previous, ok := out["before_backup"].(*webBackupInfo)
	if !ok || previous == nil {
		t.Fatalf("current tree was not backed up first: %+v", out)
	}
	if previous.Note != "回滚前当前版" {
		t.Fatalf("pre-rollback note = %q", previous.Note)
	}
	if contents := webTestReadZip(t, previous.Path); contents["index.html"] != "new homepage" || contents["new.txt"] != "new file" {
		t.Fatalf("pre-rollback snapshot changed: %+v", contents)
	}
	if _, err := os.Stat(selected.Path); err != nil {
		t.Fatalf("selected backup was not retained: %v", err)
	}
	mgr := NewManager(c.cfg, c.paths)
	if err := mgr.LoadAll(); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewConnector(c.cfg, mgr, c.paths)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := restarted.ListWebBackups("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, backup := range listed["backups"].([]webBackupInfo) {
		roles[backup.File] = backup.RollbackRole
		if backup.RollbackRole != "" && backup.RollbackAt == "" {
			t.Fatal("marked backup lost rollback time")
		}
	}
	if roles[selected.File] != "target" || roles[previous.File] != "before" {
		t.Fatalf("rollback labels did not survive Agent restart: %+v", roles)
	}
	for _, backup := range listed["backups"].([]webBackupInfo) {
		if backup.File == previous.File && backup.Note != previous.Note {
			t.Fatalf("pre-rollback note did not survive Agent restart: %+v", backup)
		}
	}
	if _, exists := c.mgr.webBackupReceipts[prepared["backup_id"].(string)]; exists {
		t.Fatal("receipt for pre-rollback root remained valid")
	}
}

func TestWebRollbackRejectsUnsafeArchiveAndStaleTarget(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "current")
	c := testConnector(t, testSpec(t, root))
	prepared, err := c.PrepareWebBackup("app", "web")
	if err != nil {
		t.Fatal(err)
	}
	backup := prepared["backup"].(*webBackupInfo)
	base := proto.WebRollbackPayload{Scope: "web", File: backup.File, ExpectedPath: backup.Path}
	for _, changed := range []proto.WebRollbackPayload{
		{Scope: "", File: backup.File, ExpectedPath: backup.Path},
		{Scope: "web", File: "../escape.zip", ExpectedPath: backup.Path},
		{Scope: "web", File: backup.File, ExpectedPath: filepath.Join(t.TempDir(), backup.File)},
	} {
		if _, err := c.RollbackWebDir("app", changed); err == nil {
			t.Errorf("unsafe rollback target accepted: %+v", changed)
		}
	}
	malicious := filepath.Join(t.TempDir(), "malicious.zip")
	f, err := os.Create(malicious)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(f)
	entry, err := writer.Create("../outside.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("escape")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(malicious, backup.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RollbackWebDir("app", base); err == nil || !strings.Contains(err.Error(), "非法") {
		t.Fatalf("escaping ZIP entry was accepted: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "index.html")); err != nil || string(data) != "current" {
		t.Fatalf("rejected archive changed root: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "outside.txt")); !os.IsNotExist(err) {
		t.Fatalf("ZIP escaped root: %v", err)
	}
}

func TestWebRollbackKeepsSelectedOldestBackupDuringRetention(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "original")
	c := testConnector(t, testSpec(t, root))
	first, err := c.PrepareWebBackup("app", "web")
	if err != nil {
		t.Fatal(err)
	}
	selected := first["backup"].(*webBackupInfo)
	for i := 0; i < 4; i++ {
		webTestWrite(t, root, "index.html", string(rune('A'+i)))
		if _, _, err := writeWebBackupZip(root, filepath.Dir(selected.Path), time.Now().Add(time.Duration(i+1)*time.Hour), []byte{byte(i), 0, 0, 0, 0, 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
	}
	webTestWrite(t, root, "index.html", "latest")
	if _, err := c.RollbackWebDir("app", proto.WebRollbackPayload{Scope: "web", File: selected.File, ExpectedPath: selected.Path}); err != nil {
		t.Fatal(err)
	}
	backups := webTestBackups(t, c, "app", "web")
	if len(backups) != backupsKeep {
		t.Fatalf("retention after rollback=%d, want %d", len(backups), backupsKeep)
	}
	if _, err := os.Stat(selected.Path); err != nil {
		t.Fatalf("selected oldest backup was pruned: %v", err)
	}
}

func TestWebRollbackMarkerRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	makePathTestSymlink(t, outside, filepath.Join(dir, webRollbackStateName))
	state := webRollbackState{Version: 1, Target: "20261015-120000.123456789-0123456789abcdef.zip", At: time.Now()}
	if err := saveWebRollbackState(dir, state); err == nil {
		t.Fatal("symlinked marker file was overwritten")
	}
	if _, err := loadWebRollbackState(dir); err == nil {
		t.Fatal("symlinked marker file was read")
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "untouched" {
		t.Fatalf("outside file changed: %q %v", data, err)
	}
}

func TestWebRollbackCorruptMarkerDoesNotHideArchives(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "original")
	c := testConnector(t, testSpec(t, root))
	prepared, err := c.PrepareWebBackup("app", "web")
	if err != nil {
		t.Fatal(err)
	}
	backup := prepared["backup"].(*webBackupInfo)
	if err := os.WriteFile(filepath.Join(filepath.Dir(backup.Path), webRollbackStateName), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := c.ListWebBackups("app", "web")
	if err != nil {
		t.Fatal(err)
	}
	archives := listed["backups"].([]webBackupInfo)
	if len(archives) != 1 || archives[0].File != backup.File || listed["rollback_marker_error"] == nil {
		t.Fatalf("corrupt marker concealed backup: %+v", listed)
	}
}
