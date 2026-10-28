package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

const deleteTestJarBackup = "20000101-010101.jar"

func makeDeleteJarBackup(t *testing.T, c *Connector, file string) string {
	t.Helper()
	webTestWrite(t, c.serviceBackupDir("app"), file, "historical JAR")
	path, err := filepath.EvalSymlinks(filepath.Join(c.serviceBackupDir("app"), file))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func assertBackupStillExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("protected file disappeared: %s: %v", path, err)
	}
}

func TestDeleteBackupJarRemovesOnlyRequestedHistory(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	target := makeDeleteJarBackup(t, c, deleteTestJarBackup)
	other := makeDeleteJarBackup(t, c, "20000102-010101.jar")
	unowned := makeDeleteJarBackup(t, c, "manual.jar")
	result, err := c.DeleteBackup("app", proto.DeleteBackupPayload{File: deleteTestJarBackup, ExpectedPath: target})
	if err != nil || result["result"] != "ok" || result["file"] != deleteTestJarBackup || result["scope"] != "" {
		t.Fatalf("delete: %#v %v", result, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("selected backup still exists")
	}
	for _, path := range []string{other, unowned, spec.JarPath} {
		assertBackupStillExists(t, path)
	}
	if contents, err := os.ReadFile(spec.JarPath); err != nil || string(contents) != "jar" {
		t.Fatalf("current JAR changed: %q %v", contents, err)
	}
	if _, err := c.DeleteBackup("app", proto.DeleteBackupPayload{File: deleteTestJarBackup}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("missing backup error is unclear: %v", err)
	}
	payload, err := json.Marshal(proto.DeleteBackupPayload{File: filepath.Base(other)})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := c.handle(&proto.Message{Action: proto.ActionDeleteBackup, Name: "app", Payload: payload}); err != nil || !json.Valid(out) {
		t.Fatalf("delete dispatch: %s %v", out, err)
	}
}

func TestDeleteBackupWebRevokesOnlyDeletedArchiveReceipts(t *testing.T) {
	root, second := t.TempDir(), t.TempDir()
	webTestWrite(t, root, "index.html", "first frontend")
	webTestWrite(t, second, "index.html", "second frontend")
	c := testConnector(t, testSpec(t, root, second))
	first, err := c.PrepareWebBackup("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	other, err := c.PrepareWebBackup("app", "web:1")
	if err != nil {
		t.Fatal(err)
	}
	backup, otherBackup := first["backup"].(*webBackupInfo), other["backup"].(*webBackupInfo)
	id, otherID := first["backup_id"].(string), other["backup_id"].(string)
	payload := proto.DeleteBackupPayload{File: backup.File, Scope: "web:0", ExpectedPath: backup.Path}
	// An old UI's web:0 must not delete a same-named file from the newly indexed root.
	sup, _ := c.mgr.Get("app")
	copy := *sup.Spec()
	copy.WebDirs = []string{second, root}
	sup.SetSpec(&copy)
	otherTarget := filepath.Join(filepath.Dir(otherBackup.Path), backup.File)
	if err := os.WriteFile(otherTarget, []byte("different root backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeleteBackup("app", payload); err == nil || !strings.Contains(err.Error(), "路径已改变") {
		t.Fatalf("stale directory index accepted: %v", err)
	}
	assertBackupStillExists(t, otherTarget)
	copy.WebDirs = []string{root, second}
	sup.SetSpec(&copy)
	if out, err := c.DeleteBackup("app", payload); err != nil || out["scope"] != "web:0" {
		t.Fatalf("delete frontend backup: %#v %v", out, err)
	}
	if _, exists := c.mgr.webBackupReceipts[id]; exists {
		t.Fatal("deleted archive receipt remains valid")
	}
	if _, exists := c.mgr.webBackupReceipts[otherID]; !exists {
		t.Fatal("another root's receipt was revoked")
	}
	called := false
	if _, err := c.PutFile("app", webTestPut("index.html", id), func(_, _, _ string, _ int64, _ string) error { called = true; return nil }); err == nil || called {
		t.Fatal("deleted backup receipt allowed an unprotected write")
	}
	for path, want := range map[string]string{root: "first frontend", second: "second frontend"} {
		contents, err := os.ReadFile(filepath.Join(path, "index.html"))
		if err != nil || string(contents) != want {
			t.Fatalf("frontend changed while deleting backup: %q %v", contents, err)
		}
	}
	assertBackupStillExists(t, otherBackup.Path)
}

func TestDeleteBackupRejectsUnsafeNamesPathsAndService(t *testing.T) {
	c := testConnector(t, testSpec(t, t.TempDir()))
	target := makeDeleteJarBackup(t, c, deleteTestJarBackup)
	for _, file := range []string{"", "../" + deleteTestJarBackup, "./" + deleteTestJarBackup, target, "manual.jar", "20000101-010101.jar/", "20000101-010101.jar:stream", "*.jar"} {
		if _, err := c.DeleteBackup("app", proto.DeleteBackupPayload{File: file}); err == nil {
			t.Errorf("accepted unsafe filename %q", file)
		}
	}
	for _, scope := range []string{"unknown", "webfoo", "web:", "web:-1", "web:9"} {
		if _, err := c.DeleteBackup("app", proto.DeleteBackupPayload{File: deleteTestJarBackup, Scope: scope}); err == nil {
			t.Errorf("accepted invalid backup scope %q", scope)
		}
	}
	for _, expected := range []string{"relative/path", filepath.Join(t.TempDir(), deleteTestJarBackup)} {
		if _, err := c.DeleteBackup("app", proto.DeleteBackupPayload{File: deleteTestJarBackup, ExpectedPath: expected}); err == nil {
			t.Errorf("accepted wrong expected path %q", expected)
		}
	}
	if _, err := c.DeleteBackup("missing", proto.DeleteBackupPayload{File: deleteTestJarBackup}); err == nil {
		t.Fatal("unknown service allowed deletion")
	}
	assertBackupStillExists(t, target)
}

func TestDeleteBackupRejectsLinksDirectoriesAndUnsafeAncestors(t *testing.T) {
	for _, kind := range []string{"leaf-link", "leaf-directory", "service-link", "backups-link", "web-hash-link"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			webTestWrite(t, root, "index.html", "frontend")
			c := testConnector(t, testSpec(t, root))
			payload := proto.DeleteBackupPayload{File: deleteTestJarBackup}
			outside := filepath.Join(t.TempDir(), "untouched.jar")
			if err := os.WriteFile(outside, []byte("untouched"), 0o600); err != nil {
				t.Fatal(err)
			}
			var protected string
			switch kind {
			case "leaf-link", "leaf-directory":
				if err := os.MkdirAll(c.serviceBackupDir("app"), 0o700); err != nil {
					t.Fatal(err)
				}
				protected = filepath.Join(c.serviceBackupDir("app"), payload.File)
				if kind == "leaf-link" {
					makePathTestSymlink(t, outside, protected)
				} else if err := os.Mkdir(protected, 0o700); err != nil {
					t.Fatal(err)
				}
			case "service-link":
				external := t.TempDir()
				webTestWrite(t, external, payload.File, "untouched")
				makePathTestSymlink(t, external, c.serviceBackupDir("app"))
				protected = filepath.Join(external, payload.File)
			case "backups-link":
				external := t.TempDir()
				webTestWrite(t, external, "app/"+payload.File, "untouched")
				if err := os.Remove(c.paths.BackupsDir()); err != nil {
					t.Fatal(err)
				}
				makePathTestSymlink(t, external, c.paths.BackupsDir())
				protected = filepath.Join(external, "app", payload.File)
			case "web-hash-link":
				prepared, err := c.PrepareWebBackup("app", "web")
				if err != nil {
					t.Fatal(err)
				}
				backup := prepared["backup"].(*webBackupInfo)
				dir := filepath.Dir(backup.Path)
				if err := os.Rename(dir, dir+"-moved"); err != nil {
					t.Fatal(err)
				}
				makePathTestSymlink(t, dir+"-moved", dir)
				protected = filepath.Join(dir+"-moved", backup.File)
				payload.File, payload.Scope = backup.File, "web"
			}
			if _, err := c.DeleteBackup("app", payload); err == nil {
				t.Fatal("unsafe delete target accepted")
			}
			assertBackupStillExists(t, protected)
			if contents, err := os.ReadFile(outside); err != nil || string(contents) != "untouched" {
				t.Fatalf("outside file changed: %q %v", contents, err)
			}
		})
	}
}

func TestDeleteBackupRejectsAnyConfiguredLiveJar(t *testing.T) {
	for _, kind := range []string{"same-service", "other-service", "hardlink", "configured-symlink", "zip-as-jar"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			webTestWrite(t, root, "index.html", "frontend")
			c := testConnector(t, testSpec(t, root))
			target := makeDeleteJarBackup(t, c, deleteTestJarBackup)
			payload := proto.DeleteBackupPayload{File: deleteTestJarBackup}
			sup, _ := c.mgr.Get("app")
			original := sup.Spec().JarPath
			switch kind {
			case "same-service":
				copy := *sup.Spec()
				copy.JarPath = target
				sup.SetSpec(&copy)
			case "other-service", "configured-symlink":
				path := target
				if kind == "configured-symlink" {
					path = filepath.Join(t.TempDir(), "live.jar")
					makePathTestSymlink(t, target, path)
				}
				if err := c.mgr.Add(&ServiceSpec{Name: "other", JarPath: path}); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(original, target); err != nil {
					t.Skipf("hardlink fixture unavailable: %v", err)
				}
			case "zip-as-jar":
				prepared, err := c.PrepareWebBackup("app", "web")
				if err != nil {
					t.Fatal(err)
				}
				backup := prepared["backup"].(*webBackupInfo)
				target = backup.Path
				payload.File, payload.Scope, payload.ExpectedPath = backup.File, "web", backup.Path
				if err := c.mgr.Add(&ServiceSpec{Name: "zip-user", JarPath: backup.Path}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := c.DeleteBackup("app", payload); err == nil || !strings.Contains(err.Error(), "当前 JAR") {
				t.Fatalf("configured live JAR accepted for deletion: %v", err)
			}
			assertBackupStillExists(t, target)
			assertBackupStillExists(t, original)
		})
	}
}

func TestDeleteBackupWaitsForInFlightJarUpdate(t *testing.T) {
	spec := testSpec(t)
	spec.Exec = []string{"custom-runner"} // 此测试只验证备份锁，上传内容不是实际 ZIP JAR。
	c := testConnector(t, spec)
	other, err := NewConnector(c.cfg, c.mgr, c.paths)
	if err != nil {
		t.Fatal(err)
	}
	target := makeDeleteJarBackup(t, c, deleteTestJarBackup)
	started, release := make(chan struct{}), make(chan struct{})
	updated, deleted := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := c.UpdateJar("app", proto.UpdateJarPayload{TransferID: "test"}, func(_, dst, _ string, _ int64, _ string) error {
			close(started)
			<-release
			return os.WriteFile(dst, []byte("new deployed JAR"), 0o600)
		})
		updated <- err
	}()
	<-started
	go func() {
		_, err := other.DeleteBackup("app", proto.DeleteBackupPayload{File: deleteTestJarBackup})
		deleted <- err
	}()
	select {
	case err := <-deleted:
		close(release)
		t.Fatalf("delete bypassed active JAR update: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	assertBackupStillExists(t, target)
	close(release)
	if err := <-updated; err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if contents, err := os.ReadFile(spec.JarPath); err != nil || string(contents) != "new deployed JAR" {
		t.Fatalf("updated JAR changed during backup deletion: %q %v", contents, err)
	}
}

func TestDeleteBackupFileLocksAndConfigurationReferenceBoundary(t *testing.T) {
	for _, action := range []string{"update", "rollback", "list", "delete-jar", "delete-web"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			webTestWrite(t, root, "index.html", "frontend")
			c := testConnector(t, testSpec(t, root))
			makeDeleteJarBackup(t, c, deleteTestJarBackup)
			payload := proto.DeleteBackupPayload{File: deleteTestJarBackup}
			if action == "delete-web" {
				prepared, err := c.PrepareWebBackup("app", "web")
				if err != nil {
					t.Fatal(err)
				}
				backup := prepared["backup"].(*webBackupInfo)
				payload.File, payload.Scope = backup.File, "web"
				c.mgr.webFilesMu.Lock()
			} else {
				c.mgr.jarFilesMu.Lock()
			}
			done := make(chan error, 1)
			go func() {
				var err error
				switch action {
				case "update":
					_, err = c.UpdateJar("missing", proto.UpdateJarPayload{})
				case "rollback":
					_, err = c.Rollback("missing", proto.RollbackPayload{})
				case "list":
					_, err = c.ListBackups("missing")
				default:
					_, err = c.DeleteBackup("app", payload)
				}
				done <- err
			}()
			var early bool
			select {
			case <-done:
				early = true
			case <-time.After(20 * time.Millisecond):
			}
			if action == "delete-web" {
				c.mgr.webFilesMu.Unlock()
			} else {
				c.mgr.jarFilesMu.Unlock()
			}
			if early {
				t.Fatal("operation bypassed the manager file mutex")
			}
			<-done
		})
	}
	t.Run("changed-reference", func(t *testing.T) {
		c := testConnector(t, testSpec(t))
		target := makeDeleteJarBackup(t, c, deleteTestJarBackup)
		c.mgr.opMu.Lock()
		done := make(chan error, 1)
		go func() {
			_, err := c.DeleteBackup("app", proto.DeleteBackupPayload{File: deleteTestJarBackup})
			done <- err
		}()
		select {
		case err := <-done:
			c.mgr.opMu.Unlock()
			t.Fatalf("delete bypassed configuration mutation: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		sup, _ := c.mgr.Get("app")
		copy := *sup.Spec()
		copy.JarPath = target
		sup.SetSpec(&copy)
		c.mgr.opMu.Unlock()
		if err := <-done; err == nil || !strings.Contains(err.Error(), "当前 JAR") {
			t.Fatalf("new live JAR reference was missed: %v", err)
		}
		assertBackupStillExists(t, target)
	})
}
