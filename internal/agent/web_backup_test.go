package agent

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func webTestWrite(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func webTestReadZip(t *testing.T, path string) map[string]string {
	t.Helper()
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	files := map[string]string{}
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		in, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(in)
		closeErr := in.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("read archive: %v %v", err, closeErr)
		}
		files[entry.Name] = string(data)
	}
	return files
}

func webTestUpload(content []byte) fileDownloader {
	return func(_ string, dst, _ string, _ int64, _ string) error {
		return os.WriteFile(dst, content, 0o600)
	}
}

func webTestPut(path, id string) proto.PutFilePayload {
	return proto.PutFilePayload{Scope: "web", Path: path, WebBackupID: id, TransferID: "test", FileID: "0123456789abcdef.bin"}
}

func webTestBackups(t *testing.T, c *Connector, name, scope string) []webBackupInfo {
	t.Helper()
	result, err := c.ListWebBackups(name, scope)
	if err != nil {
		t.Fatal(err)
	}
	return result["backups"].([]webBackupInfo)
}

func TestWebBackupWholeTreeAndOneReceiptPerUpdate(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "old html")
	webTestWrite(t, root, "assets/app.js", "old js")
	if err := os.Mkdir(filepath.Join(root, "empty-directory"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := testConnector(t, testSpec(t, root))
	prepared, err := c.PrepareWebBackup("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	id := prepared["backup_id"].(string)
	backup := prepared["backup"].(*webBackupInfo)
	if id == "" || prepared["skipped"] != false || backup.Size == 0 || !strings.HasSuffix(backup.File, ".zip") {
		t.Fatalf("invalid preparation: %#v", prepared)
	}
	if webPathContains(root, backup.Path) {
		t.Fatal("backup was placed inside the public web directory")
	}
	before := webTestReadZip(t, backup.Path)
	if len(before) != 2 || before["index.html"] != "old html" || before["assets/app.js"] != "old js" {
		t.Fatalf("whole tree not preserved: %#v", before)
	}
	for _, path := range []string{"index.html", "assets/app.js", "assets/new.css"} {
		result, err := c.PutFile("app", webTestPut(path, id), webTestUpload([]byte("new")))
		if err != nil {
			t.Fatal(err)
		}
		if result["web_backup"].(map[string]any)["backup_id"] != id {
			t.Fatal("upload did not return its backup receipt")
		}
	}
	if got := webTestBackups(t, c, "app", "web"); len(got) != 1 || got[0].Path != backup.Path {
		t.Fatalf("one update generated multiple backups: %#v", got)
	}
	if after := webTestReadZip(t, backup.Path); after["index.html"] != "old html" || len(after) != 2 {
		t.Fatalf("original snapshot changed: %#v", after)
	}
}

func TestWebBackupAutomaticArchiveUploadAndRetention(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "original")
	c := testConnector(t, testSpec(t, root))
	var payload bytes.Buffer
	writer := zip.NewWriter(&payload)
	entry, err := writer.Create("assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("archive update")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	p := webTestPut("", "")
	p.Extract = true
	out, err := c.PutFile("app", p, webTestUpload(payload.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	initial := out["web_backup"].(map[string]any)
	firstID := initial["backup_id"].(string)
	first := initial["backup"].(*webBackupInfo)
	if got := webTestReadZip(t, first.Path); len(got) != 1 || got["index.html"] != "original" {
		t.Fatalf("archive upload backup includes new data: %#v", got)
	}
	if got, err := os.ReadFile(filepath.Join(root, "assets", "app.js")); err != nil || string(got) != "archive update" {
		t.Fatalf("archive was not deployed: %q %v", got, err)
	}
	manual := filepath.Join(filepath.Dir(first.Path), "keep-manual.zip")
	if err := os.WriteFile(manual, []byte("not owned by JarPilot"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := c.PutFile("app", webTestPut("index.html", ""), webTestUpload([]byte(fmt.Sprint(i)))); err != nil {
			t.Fatal(err)
		}
	}
	backups := webTestBackups(t, c, "app", "web")
	if len(backups) != backupsKeep {
		t.Fatalf("retained %d backups instead of %d", len(backups), backupsKeep)
	}
	for i := 1; i < len(backups); i++ {
		if backups[i-1].File <= backups[i].File {
			t.Fatal("list is not newest first")
		}
	}
	if _, err := os.Stat(first.Path); !os.IsNotExist(err) {
		t.Fatal("oldest generated backup was not removed")
	}
	if _, err := os.Stat(manual); err != nil {
		t.Fatal("retention removed an unrelated ZIP")
	}
	called := false
	if _, err := c.PutFile("app", webTestPut("index.html", firstID), func(_, _, _ string, _ int64, _ string) error { called = true; return nil }); err == nil || called {
		t.Fatal("pruned backup receipt allowed a write")
	}
}

func TestWebFolderSyncReplacesStaleFilesWithoutGrowingNextBackup(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "old page")
	webTestWrite(t, root, "assets/old-hash.js", "old asset")
	webTestWrite(t, root, "index.html.bak", "older copy")
	c := testConnector(t, testSpec(t, root))
	prepared, err := c.PrepareWebBackup("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	id := prepared["backup_id"].(string)
	before := prepared["backup"].(*webBackupInfo)
	var payload bytes.Buffer
	writer := zip.NewWriter(&payload)
	for name, body := range map[string]string{"index.html": "new page", "assets/new-hash.js": "new asset"} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	p := webTestPut("", id)
	p.Extract, p.SyncDirectory = true, true
	result, err := c.PutFile("app", p, webTestUpload(payload.Bytes()))
	if err != nil || result["replaced"] != true {
		t.Fatalf("folder sync failed: %+v %v", result, err)
	}
	if got := webTestReadZip(t, before.Path); len(got) != 3 || got["assets/old-hash.js"] != "old asset" {
		t.Fatalf("old tree backup lost files: %+v", got)
	}
	for _, stale := range []string{"assets/old-hash.js", "index.html.bak"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(stale))); !os.IsNotExist(err) {
			t.Fatalf("stale file %s survived full sync: %v", stale, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "assets", "new-hash.js")); err != nil || string(data) != "new asset" {
		t.Fatalf("new asset missing: %q %v", data, err)
	}
	next, err := c.PrepareWebBackup("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	after := webTestReadZip(t, next["backup"].(*webBackupInfo).Path)
	if len(after) != 2 || after["assets/new-hash.js"] != "new asset" {
		t.Fatalf("next backup still includes stale files: %+v", after)
	}
	if _, err := c.PutFile("app", webTestPut("index.html", next["backup_id"].(string)), webTestUpload([]byte("single edit"))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "index.html.bak")); !os.IsNotExist(err) {
		t.Fatalf("per-file frontend update recreated .bak despite whole-tree backup: %v", err)
	}
	invalid, err := c.PrepareWebBackup("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	p.WebBackupID = invalid["backup_id"].(string)
	if _, err := c.PutFile("app", p, webTestUpload([]byte("not a zip"))); err == nil {
		t.Fatal("invalid frontend archive replaced live directory")
	}
	if data, err := os.ReadFile(filepath.Join(root, "index.html")); err != nil || string(data) != "single edit" {
		t.Fatalf("invalid archive changed live file: %q %v", data, err)
	}
	if _, err := c.RollbackWebDir("app", proto.WebRollbackPayload{Scope: "web:0", File: before.File, ExpectedPath: before.Path}); err != nil {
		t.Fatalf("full-sync backup could not restore old tree: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "assets", "old-hash.js")); err != nil || string(data) != "old asset" {
		t.Fatalf("rollback did not restore old asset: %q %v", data, err)
	}
}

func TestWebFolderSyncFirstDeployment(t *testing.T) {
	root := filepath.Join(t.TempDir(), "dist")
	c := testConnector(t, testSpec(t, root))
	prepared, err := c.PrepareWebBackup("app", "web:0")
	if err != nil || prepared["skipped"] != true {
		t.Fatalf("first deployment backup: %+v %v", prepared, err)
	}
	var payload bytes.Buffer
	writer := zip.NewWriter(&payload)
	entry, err := writer.Create("index.html")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = entry.Write([]byte("first page"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	p := webTestPut("", prepared["backup_id"].(string))
	p.Extract, p.SyncDirectory = true, true
	if _, err := c.PutFile("app", p, webTestUpload(payload.Bytes())); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "index.html")); err != nil || string(data) != "first page" {
		t.Fatalf("first deployment file missing: %q %v", data, err)
	}
}

func TestWebFolderSyncUsesSelectedDirectoryAcrossMultipleWebDirs(t *testing.T) {
	base := t.TempDir()
	dirs := []string{filepath.Join(base, "dist"), filepath.Join(base, "admin"), filepath.Join(base, "mobile")}
	for _, dir := range dirs {
		webTestWrite(t, dir, "index.html", "old-"+filepath.Base(dir))
		webTestWrite(t, dir, "assets/stale.js", "stale")
	}
	c := testConnector(t, testSpec(t, dirs...))
	for index, dir := range dirs {
		scope := fmt.Sprintf("web:%d", index)
		prepared, err := c.PrepareWebBackup("app", scope)
		if err != nil {
			t.Fatalf("%s prepare: %v", scope, err)
		}
		before := prepared["backup"].(*webBackupInfo)
		if got := webTestReadZip(t, before.Path)["index.html"]; got != "old-"+filepath.Base(dir) {
			t.Fatalf("%s backed up wrong directory: %q", scope, got)
		}
		var payload bytes.Buffer
		writer := zip.NewWriter(&payload)
		entry, err := writer.Create("index.html")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = entry.Write([]byte("new-" + filepath.Base(dir)))
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		p := webTestPut("", prepared["backup_id"].(string))
		p.Scope, p.Extract, p.SyncDirectory = scope, true, true
		if _, err := c.PutFile("app", p, webTestUpload(payload.Bytes())); err != nil {
			t.Fatalf("%s update: %v", scope, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "assets", "stale.js")); !os.IsNotExist(err) {
			t.Fatalf("%s retained stale asset: %v", scope, err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "index.html")); err != nil || string(data) != "new-"+filepath.Base(dir) {
			t.Fatalf("%s wrote wrong directory: %q %v", scope, data, err)
		}
		next, err := c.PrepareWebBackup("app", scope)
		if err != nil {
			t.Fatal(err)
		}
		if got := webTestReadZip(t, next["backup"].(*webBackupInfo).Path); len(got) != 1 || got["index.html"] != "new-"+filepath.Base(dir) {
			t.Fatalf("%s next backup still grew: %+v", scope, got)
		}
	}
}

func TestWebBackupFirstDeploymentAndScopeIsolation(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			root, second := t.TempDir(), t.TempDir()
			if missing {
				root = filepath.Join(root, "not-created")
			}
			c := testConnector(t, testSpec(t, root, second))
			listed, err := c.ListWebBackups("app", "web")
			if err != nil || len(listed["backups"].([]webBackupInfo)) != 0 {
				t.Fatalf("initial list: %#v %v", listed, err)
			}
			if _, err := os.Stat(listed["path"].(string)); !os.IsNotExist(err) {
				t.Fatal("listing created a backup directory")
			}
			prepared, err := c.PrepareWebBackup("app", "web")
			if err != nil || prepared["skipped"] != true || prepared["reason"] == "" {
				t.Fatalf("first deployment was not explicitly skipped: %#v %v", prepared, err)
			}
			id := prepared["backup_id"].(string)
			for _, name := range []string{"index.html", "app.js"} {
				if _, err := c.PutFile("app", webTestPut(name, id), webTestUpload([]byte("first deployment"))); err != nil {
					t.Fatal(err)
				}
			}
			if len(webTestBackups(t, c, "app", "web")) != 0 {
				t.Fatal("first deployment receipt unexpectedly generated a later partial backup")
			}
			p := webTestPut("index.html", id)
			p.Scope = "web:1"
			if _, err := c.PutFile("app", p, webTestUpload([]byte("wrong scope"))); err == nil {
				t.Fatal("receipt accepted another web root")
			}
			if _, err := os.Stat(filepath.Join(second, "index.html")); !os.IsNotExist(err) {
				t.Fatal("wrong scope receipt changed the other directory")
			}
		})
	}
}

func TestWebBackupRetentionKeepsCurrentArchiveAfterClockRollback(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "current")
	c := testConnector(t, testSpec(t, root))
	first, err := c.PrepareWebBackup("app", "web")
	if err != nil {
		t.Fatal(err)
	}
	dir := first["path"].(string)
	for i := 0; i < backupsKeep; i++ {
		if _, _, err := writeWebBackupZip(root, dir, time.Now().Add(24*time.Hour+time.Duration(i)*time.Second), []byte{byte(i), 0, 0, 0, 0, 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
	}
	prepared, err := c.PrepareWebBackup("app", "web")
	if err != nil {
		t.Fatal(err)
	}
	backup := prepared["backup"].(*webBackupInfo)
	if _, err := os.Stat(backup.Path); err != nil {
		t.Fatalf("retention deleted this update's backup: %v", err)
	}
	if len(webTestBackups(t, c, "app", "web")) != backupsKeep {
		t.Fatal("clock rollback broke backup retention")
	}
	if _, err := c.PutFile("app", webTestPut("index.html", prepared["backup_id"].(string)), webTestUpload([]byte("new"))); err != nil {
		t.Fatalf("fresh receipt is unusable after clock rollback: %v", err)
	}
}

func TestWebBackupInvalidReceiptsNeverDownloadOrWrite(t *testing.T) {
	for _, kind := range []string{"unknown", "expired", "restart", "other-service", "changed-root", "missing-zip", "changed-zip"} {
		t.Run(kind, func(t *testing.T) {
			root, second := t.TempDir(), t.TempDir()
			webTestWrite(t, root, "index.html", "untouched")
			webTestWrite(t, second, "index.html", "other untouched")
			c := testConnector(t, testSpec(t, root))
			prepared, err := c.PrepareWebBackup("app", "web")
			if err != nil {
				t.Fatal(err)
			}
			id, name := prepared["backup_id"].(string), "app"
			receipt := c.mgr.webBackupReceipts[id]
			switch kind {
			case "unknown":
				id = "not-a-real-receipt"
			case "expired":
				receipt.expires = time.Now().Add(-time.Second)
				c.mgr.webBackupReceipts[id] = receipt
			case "restart":
				c.mgr.webBackupReceipts = nil
			case "other-service":
				other := testSpec(t, root)
				other.Name = "other"
				if err := c.mgr.Add(other); err != nil {
					t.Fatal(err)
				}
				name = "other"
			case "changed-root":
				sup, _ := c.mgr.Get("app")
				copy := *sup.Spec()
				copy.WebDirs = []string{second}
				sup.SetSpec(&copy)
			case "missing-zip":
				if err := os.Remove(receipt.backup.Path); err != nil {
					t.Fatal(err)
				}
			case "changed-zip":
				if err := os.WriteFile(receipt.backup.Path, []byte("modified"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			called := false
			_, err = c.PutFile(name, webTestPut("nested/index.html", id), func(_, _, _ string, _ int64, _ string) error { called = true; return nil })
			if err == nil || called {
				t.Fatal("invalid receipt reached download")
			}
			for _, path := range []string{root, second} {
				if _, err := os.Stat(filepath.Join(path, "nested")); !os.IsNotExist(err) {
					t.Fatal("invalid receipt created a target directory")
				}
			}
		})
	}
}

func TestWebBackupUnsafeSourcesAndDestinationsFailBeforeUpload(t *testing.T) {
	for _, kind := range []string{"source-link", "source-socket", "backup-link", "backup-file", "inside-public", "source-inside-backups"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			webTestWrite(t, root, "index.html", "unchanged")
			c := testConnector(t, testSpec(t, root))
			sup, _ := c.mgr.Get("app")
			switch kind {
			case "source-link":
				makePathTestSymlink(t, filepath.Join(root, "index.html"), filepath.Join(root, "linked"))
			case "source-socket":
				if runtime.GOOS == "windows" {
					t.Skip("Unix socket fixture")
				}
				listener, err := net.Listen("unix", filepath.Join(root, "socket"))
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
			case "backup-link":
				makePathTestSymlink(t, t.TempDir(), filepath.Join(c.paths.BackupsDir(), "app"))
			case "backup-file":
				webTestWrite(t, c.paths.BackupsDir(), "app", "not a directory")
			case "inside-public":
				other := testSpec(t, c.paths.Base)
				other.Name = "public"
				if err := c.mgr.Add(other); err != nil {
					t.Fatal(err)
				}
			case "source-inside-backups":
				root = filepath.Join(c.paths.BackupsDir(), "served")
				webTestWrite(t, root, "index.html", "unchanged")
				copy := *sup.Spec()
				copy.WebDirs = []string{root}
				sup.SetSpec(&copy)
			}
			called := false
			_, err := c.PutFile("app", webTestPut("index.html", ""), func(_, _, _ string, _ int64, _ string) error { called = true; return nil })
			if err == nil || called {
				t.Fatalf("unsafe tree/destination allowed an upload: %v", err)
			}
			if got, err := os.ReadFile(filepath.Join(root, "index.html")); err != nil || string(got) != "unchanged" {
				t.Fatalf("failed backup changed frontend: %q %v", got, err)
			}
			if kind == "source-link" || kind == "source-socket" {
				_, dir, err := c.webBackupLocation("app", "web", sup)
				if err != nil {
					t.Fatal(err)
				}
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 0 {
					t.Fatalf("failed ZIP left incomplete files: %v %v", entries, err)
				}
			}
		})
	}
}

func TestWebBackupSerializesConnectorsAndPinsWriteRoot(t *testing.T) {
	root, second := t.TempDir(), t.TempDir()
	webTestWrite(t, root, "index.html", "original root")
	webTestWrite(t, second, "index.html", "second root")
	c := testConnector(t, testSpec(t, root))
	other, err := NewConnector(c.cfg, c.mgr, c.paths)
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := c.PutFile("app", webTestPut("index.html", ""), func(_, dst, _ string, _ int64, _ string) error {
			close(started)
			<-release
			return os.WriteFile(dst, []byte("deployed to original root"), 0o600)
		})
		done <- err
	}()
	<-started
	// Manager.mu must remain available throughout the file transfer.
	sup, err := c.mgr.Get("app")
	if err != nil {
		t.Fatal(err)
	}
	copy := *sup.Spec()
	copy.WebDirs = []string{second}
	sup.SetSpec(&copy)
	var finished int32
	backupDone := make(chan error, 1)
	go func() {
		_, err := other.PrepareWebBackup("app", "web")
		atomic.StoreInt32(&finished, 1)
		backupDone <- err
	}()
	time.Sleep(30 * time.Millisecond)
	if atomic.LoadInt32(&finished) != 0 {
		close(release)
		t.Fatal("a second connector bypassed the web-file lock")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-backupDone; err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{root: "deployed to original root", second: "second root"} {
		if data, err := os.ReadFile(filepath.Join(path, "index.html")); err != nil || string(data) != want {
			t.Fatalf("write root changed: %s %q %v", path, data, err)
		}
	}
}

func TestWebBackupProtocolAndNonWebCompatibility(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "old")
	c := testConnector(t, testSpec(t, root))
	for _, action := range []string{proto.ActionWebBackups, proto.ActionWebBackup} {
		out, err := c.handle(&proto.Message{Action: action, Name: "app", Payload: json.RawMessage(`{"scope":"web"}`)})
		if err != nil || !json.Valid(out) {
			t.Fatalf("protocol %s: %s %v", action, out, err)
		}
	}
	if _, err := c.PrepareWebBackup("app", ""); err == nil {
		t.Fatal("JAR scope accepted whole-web backup")
	}
	p := webTestPut("config.yml", "unexpected-receipt")
	p.Scope = ""
	if _, err := c.PutFile("app", p, webTestUpload([]byte("bad"))); err == nil {
		t.Fatal("non-web upload silently ignored a web receipt")
	}
	p.WebBackupID = ""
	if _, err := c.PutFile("app", p, webTestUpload([]byte("ordinary config"))); err != nil {
		t.Fatal(err)
	}
}

func TestWebBackupWebMutationsShareManagerLock(t *testing.T) {
	for _, action := range []string{"write", "delete", "rename-file", "rename-directory"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			webTestWrite(t, root, "index.html", "old")
			c := testConnector(t, testSpec(t, root))
			other, err := NewConnector(c.cfg, c.mgr, c.paths)
			if err != nil {
				t.Fatal(err)
			}
			c.mgr.webFilesMu.Lock()
			started, done := make(chan struct{}), make(chan error, 1)
			go func() {
				close(started)
				var err error
				switch action {
				case "write":
					_, err = other.WriteFile("app", proto.WriteFilePayload{Scope: "web", Path: "index.html", Content: "new"})
				case "delete":
					_, err = other.DeleteFile("app", proto.FilePathPayload{Scope: "web", Path: "index.html"})
				case "rename-file":
					_, err = other.RenameFile("app", proto.RenameFilePayload{Scope: "web", Path: "index.html", NewName: "renamed.html"})
				case "rename-directory":
					_, err = other.RenameWebDir("app", proto.RenameDirPayload{Scope: "web", NewName: filepath.Base(root) + "-renamed"})
				}
				done <- err
			}()
			<-started
			select {
			case err := <-done:
				c.mgr.webFilesMu.Unlock()
				t.Fatalf("mutation bypassed snapshot lock: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
			c.mgr.webFilesMu.Unlock()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if action == "rename-directory" {
				if err := os.Rename(filepath.Join(filepath.Dir(root), filepath.Base(root)+"-renamed"), root); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
