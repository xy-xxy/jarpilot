package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"jarpilot/internal/proto"
)

func makePathTestSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func TestRelativePathPlatformSafety(t *testing.T) {
	for _, p := range []string{"", ".", "..", "../file", "/abs", `C:relative`, `C:/absolute`, `C:\absolute`, `\rooted`, `a\b`, "file:stream", "NUL", "nul.txt", "CON", "COM1.log", "LPT9", "COM¹", "a/PRN.txt", "trailing.", "trailing ", "a//b", "a/./b", "a\x00b"} {
		if validRelativePath(p) {
			t.Errorf("accepted unsafe relative path %q", p)
		}
		if _, ok := sanitizeArchivePath(p, ""); ok {
			t.Errorf("accepted unsafe archive path %q", p)
		}
	}
	for _, p := range []string{"app.yml", "conf/app.yml", ".env", "COM10.txt", "normal-file"} {
		if !validRelativePath(p) {
			t.Errorf("rejected ordinary relative path %q", p)
		}
	}
}

func TestJdkDeleteRejectsDotWithoutDeletingRoot(t *testing.T) {
	c := testConnector(t, nil)
	root := c.paths.JDKDir()
	if err := os.MkdirAll(filepath.Join(root, "jdk17"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := c.JdkDelete(proto.JdkNamePayload{Name: "."}); err == nil {
		t.Fatal("JdkDelete accepted the JDK root")
	}
	if _, err := os.Stat(filepath.Join(root, "jdk17")); err != nil {
		t.Fatalf("existing JDK was removed: %v", err)
	}
}

func TestScopeSpellingAndAbsolutePathCompatibility(t *testing.T) {
	spec := testSpec(t, t.TempDir())
	c := testConnector(t, spec)
	sup, _ := c.mgr.Get(spec.Name)
	for _, scope := range []string{"webfoo", "web:", "web:+0", "web:-1", "web:0:1", "unknown"} {
		if _, err := c.serviceScopeDir(sup, scope); err == nil {
			t.Errorf("accepted scope %q", scope)
		}
		if _, err := c.resolveFilePath(sup, filepath.Join(t.TempDir(), "file"), scope); err == nil {
			t.Errorf("absolute path bypassed invalid scope %q", scope)
		}
	}
	if _, err := c.RenameWebDir(spec.Name, proto.RenameDirPayload{NewName: "renamed"}); err == nil {
		t.Error("empty scope allowed renaming the service directory")
	}
	abs := filepath.Join(t.TempDir(), "config.yml")
	if _, err := c.WriteFile(spec.Name, proto.WriteFilePayload{Path: abs, Content: "allowed"}); err != nil {
		t.Fatalf("administrator absolute write failed: %v", err)
	}
	if result, err := c.ReadFile(spec.Name, proto.FilePathPayload{Path: abs}); err != nil || result["content"] != "allowed" {
		t.Fatalf("administrator absolute read failed: result=%v error=%v", result, err)
	}
}

func TestContainedPathSymlinkBoundaries(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	makePathTestSymlink(t, outside, filepath.Join(root, "escape"))
	for _, rel := range []string{"escape", "escape/missing/sub/file"} {
		if _, err := containedPath(root, rel); err == nil {
			t.Errorf("accepted escaping symlink %q", rel)
		}
	}
	makePathTestSymlink(t, root, filepath.Join(outside, "return"))
	if _, err := containedPath(root, "escape/return/file"); err == nil {
		t.Error("accepted a parent outside the root even though the final path returns inside")
	}
	makePathTestSymlink(t, filepath.Join(outside, "missing"), filepath.Join(root, "dangling"))
	if _, err := containedPath(root, "dangling/file"); err == nil {
		t.Error("accepted a dangling symlink ancestor")
	}
	if err := os.MkdirAll(filepath.Join(root, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	makePathTestSymlink(t, filepath.Join(root, "inside"), filepath.Join(root, "alias"))
	if _, err := containedPath(root, "alias/new/file"); err != nil {
		t.Errorf("rejected symlink within root: %v", err)
	}
	parent := t.TempDir()
	makePathTestSymlink(t, root, filepath.Join(parent, "configured-root"))
	if _, err := containedPath(filepath.Join(parent, "configured-root"), "new/file"); err != nil {
		t.Errorf("rejected configured symlink root: %v", err)
	}
}

func TestFileOperationsRejectSymlinkEscape(t *testing.T) {
	web, outside := t.TempDir(), t.TempDir()
	spec := testSpec(t, web)
	c := testConnector(t, spec)
	c.cfg.Nginx = &NginxConfig{ConfDir: web, Prefix: web, Bin: filepath.Join(web, "nginx")}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	makePathTestSymlink(t, outside, filepath.Join(web, "escape"))
	makePathTestSymlink(t, secret, filepath.Join(web, "secret.txt"))
	if err := os.MkdirAll(filepath.Join(web, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"escape/secret.txt", "secret.txt"} {
		p := proto.FilePathPayload{Path: rel, Scope: "web"}
		if _, err := c.ReadFile(spec.Name, p); err == nil {
			t.Errorf("ReadFile accepted %q", rel)
		}
		if _, err := c.WriteFile(spec.Name, proto.WriteFilePayload{Path: rel, Scope: "web", Content: "changed"}); err == nil {
			t.Errorf("WriteFile accepted %q", rel)
		}
		if _, err := c.DeleteFile(spec.Name, p); err == nil {
			t.Errorf("DeleteFile accepted %q", rel)
		}
		if _, err := c.RenameFile(spec.Name, proto.RenameFilePayload{Path: rel, Scope: "web", NewName: "moved.txt"}); err == nil {
			t.Errorf("RenameFile accepted %q", rel)
		}
		if _, err := c.NginxRead(p); err == nil {
			t.Errorf("NginxRead accepted %q", rel)
		}
		if _, err := c.NginxWrite(proto.WriteFilePayload{Path: rel, Content: "changed"}); err == nil {
			t.Errorf("NginxWrite accepted %q", rel)
		}
		if _, err := c.NginxDeleteFile(p); err == nil {
			t.Errorf("NginxDeleteFile accepted %q", rel)
		}
	}
	makePathTestSymlink(t, secret, filepath.Join(web, "logs", "linked.log"))
	if _, err := c.NginxLogTail(proto.LogsPayload{File: "linked.log"}); err == nil {
		t.Error("NginxLogTail followed escaping symlink")
	}
	data, err := os.ReadFile(secret)
	if err != nil || string(data) != "unchanged" {
		t.Fatalf("outside file changed: %q, %v", data, err)
	}
}

func TestPutFileAndSidecarsRejectSymlinkEscape(t *testing.T) {
	for _, suffix := range []string{"", ".bak", ".jptmp"} {
		t.Run("sidecar="+suffix, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			spec := testSpec(t, root)
			c := testConnector(t, spec)
			c.cfg.Nginx = &NginxConfig{ConfDir: root, Bin: filepath.Join(root, "nginx")}
			secret := filepath.Join(outside, "secret")
			if err := os.WriteFile(secret, []byte("unchanged"), 0o600); err != nil {
				t.Fatal(err)
			}
			if suffix != "" {
				if err := os.WriteFile(filepath.Join(root, "config"), []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			makePathTestSymlink(t, secret, filepath.Join(root, "config"+suffix))
			var requests int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&requests, 1)
				_, _ = w.Write([]byte("new"))
			}))
			defer srv.Close()
			p := proto.PutFilePayload{Path: "config", Scope: "web", FileID: "0123456789abcdef.bin", DownloadBaseURL: srv.URL}
			if _, err := c.PutFile(spec.Name, p); err == nil {
				t.Error("PutFile accepted symlink escape")
			}
			for _, dest := range []string{"", "bin"} {
				p.Dest = dest
				if _, err := c.NginxPutFile(p); err == nil {
					t.Errorf("NginxPutFile dest=%q accepted symlink escape", dest)
				}
			}
			if n := atomic.LoadInt32(&requests); n != 0 {
				t.Errorf("invalid destination triggered %d downloads", n)
			}
			if suffix == ".bak" {
				if _, err := c.WriteFile(spec.Name, proto.WriteFilePayload{Path: "config", Scope: "web", Content: "new"}); err == nil {
					t.Error("WriteFile followed backup symlink")
				}
				if _, err := c.NginxWrite(proto.WriteFilePayload{Path: "config", Content: "new"}); err == nil {
					t.Error("NginxWrite followed backup symlink")
				}
			}
			if data, err := os.ReadFile(secret); err != nil || string(data) != "unchanged" {
				t.Fatalf("outside file changed: %q, %v", data, err)
			}
		})
	}
}

func TestExtractUploadRejectsEscapingDestinationAndTemporaryArchive(t *testing.T) {
	for _, path := range []string{"escape", ""} {
		t.Run("path="+path, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			spec := testSpec(t, root)
			c := testConnector(t, spec)
			c.cfg.Nginx = &NginxConfig{ConfDir: root, Bin: filepath.Join(root, "nginx")}
			if path != "" {
				makePathTestSymlink(t, outside, filepath.Join(root, path))
			} else {
				makePathTestSymlink(t, filepath.Join(outside, "archive.zip"), filepath.Join(root, ".jpup.zip"))
			}
			var requests int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&requests, 1)
			}))
			defer srv.Close()
			p := proto.PutFilePayload{Path: path, Scope: "web", Extract: true, FileID: "0123456789abcdef.bin", DownloadBaseURL: srv.URL}
			if _, err := c.PutFile(spec.Name, p); err == nil {
				t.Error("PutFile accepted escaping extraction target")
			}
			for _, dest := range []string{"", "bin"} {
				p.Dest = dest
				if _, err := c.NginxPutFile(p); err == nil {
					t.Error("NginxPutFile accepted escaping extraction target")
				}
			}
			if n := atomic.LoadInt32(&requests); n != 0 {
				t.Errorf("invalid extraction target triggered %d downloads", n)
			}
		})
	}
}

func TestServiceLogsRejectUnknownServiceAndEscapingFiles(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	outside := filepath.Join(t.TempDir(), "secret.log")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	makePathTestSymlink(t, outside, filepath.Join(filepath.Dir(spec.JarPath), "outside.log"))
	makePathTestSymlink(t, outside, c.paths.ServiceLog(spec.Name))
	for _, tt := range []struct{ name, file string }{
		{"../secret", ""}, {"unknown", ""}, {spec.Name, ""}, {spec.Name, "outside.log"}, {spec.Name, "../secret.log"},
	} {
		payload, err := json.Marshal(proto.LogsPayload{File: tt.file})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.handle(&proto.Message{Action: proto.ActionLogs, Name: tt.name, Payload: payload}); err == nil {
			t.Errorf("logs accepted name=%q file=%q", tt.name, tt.file)
		}
	}
}
