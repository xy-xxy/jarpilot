package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func nginxTreeConnector(t *testing.T, proxyType, root string) *Connector {
	t.Helper()
	c := testConnector(t, nil)
	decoy := t.TempDir()
	c.cfg.Nginx = &NginxConfig{Type: proxyType, Bin: filepath.Join(decoy, proxyType), Prefix: decoy, ConfDir: root}
	if proxyType == "crest" {
		c.cfg.Nginx.ConfDir = ""
		c.cfg.Nginx.ConfFile = filepath.Join(root, "crest.yml")
	}
	return c
}

func nginxTreeFiles(t *testing.T, c *Connector, path string, offset int) ([]proto.FileInfo, map[string]any) {
	t.Helper()
	out, err := c.NginxFileTree(proto.FilePathPayload{Tree: true, Path: path, Offset: offset})
	if err != nil {
		t.Fatal(err)
	}
	return out["files"].([]proto.FileInfo), out
}

func TestNginxFileRenameKeepsPathAndRejectsUnsafeTargets(t *testing.T) {
	for _, proxyType := range []string{"nginx", "crest"} {
		t.Run(proxyType, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			webTestWrite(t, root, "sites/old.conf", "old content")
			webTestWrite(t, root, "sites/existing.conf", "existing content")
			webTestWrite(t, outside, "external.conf", "outside")
			makePathTestSymlink(t, filepath.Join(outside, "external.conf"), filepath.Join(root, "sites", "linked.conf"))
			c := nginxTreeConnector(t, proxyType, root)
			for _, p := range []proto.RenameFilePayload{
				{Path: "sites/old.conf", NewName: "existing.conf"},
				{Path: "sites/old.conf", NewName: "../escape.conf"},
				{Path: "../outside", NewName: "new.conf"},
				{Path: "sites", NewName: "new"},
				{Path: "sites/linked.conf", NewName: "renamed.conf"},
				{Path: "sites/old.conf", NewName: "new.conf", Scope: "web:0"},
			} {
				if _, err := c.NginxRenameFile(p); err == nil {
					t.Fatalf("unsafe file rename accepted: %+v", p)
				}
			}
			payload, _ := json.Marshal(proto.RenameFilePayload{Path: "sites/old.conf", NewName: "new.conf"})
			data, err := c.handle(&proto.Message{Action: proto.ActionNginxRenameFile, Payload: payload})
			if err != nil || !strings.Contains(string(data), `"path":"sites/new.conf"`) {
				t.Fatalf("file rename RPC failed: %s %v", data, err)
			}
			if _, err := os.Lstat(filepath.Join(root, "sites", "old.conf")); !os.IsNotExist(err) {
				t.Fatalf("old file still exists: %v", err)
			}
			if content, err := os.ReadFile(filepath.Join(root, "sites", "new.conf")); err != nil || string(content) != "old content" {
				t.Fatalf("renamed file changed content: %q %v", content, err)
			}
			if content, err := os.ReadFile(filepath.Join(outside, "external.conf")); err != nil || string(content) != "outside" {
				t.Fatalf("outside file changed: %q %v", content, err)
			}
		})
	}
}

func TestNginxDirectoryRenameAndRecursiveDelete(t *testing.T) {
	for _, proxyType := range []string{"nginx", "crest"} {
		t.Run(proxyType, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			webTestWrite(t, root, "sites/old/assets/app.js", "app")
			webTestWrite(t, root, "sites/taken/existing.conf", "existing")
			webTestWrite(t, outside, "keep.conf", "keep")
			c := nginxTreeConnector(t, proxyType, root)
			if _, err := c.NginxRenameDir(proto.RenameFilePayload{Path: "sites/old", NewName: "taken"}); err == nil {
				t.Fatal("rename replaced an existing directory")
			}
			for _, p := range []proto.RenameFilePayload{{Path: "", NewName: "root"}, {Path: "../outside", NewName: "bad"}, {Path: "sites/old", NewName: "../outside"}, {Path: "sites/old/assets/app.js", NewName: "file"}} {
				if _, err := c.NginxRenameDir(p); err == nil {
					t.Fatalf("unsafe directory rename accepted: %+v", p)
				}
			}
			out, err := c.NginxRenameDir(proto.RenameFilePayload{Path: "sites/old", NewName: "new"})
			if err != nil || out["path"] != "sites/new" {
				t.Fatalf("rename result: %#v %v", out, err)
			}
			if data, err := os.ReadFile(filepath.Join(root, "sites", "new", "assets", "app.js")); err != nil || string(data) != "app" {
				t.Fatalf("renamed directory lost content: %q %v", data, err)
			}
			makePathTestSymlink(t, outside, filepath.Join(root, "sites", "new", "outside-link"))
			for _, p := range []string{"", "../outside", "sites/new/assets/app.js", "sites/taken/existing.conf", "sites/new/outside-link"} {
				if _, err := c.NginxDeleteDir(proto.FilePathPayload{Path: p}); err == nil {
					t.Fatalf("unsafe directory deletion accepted: %q", p)
				}
			}
			payload, _ := json.Marshal(proto.FilePathPayload{Path: "sites/new"})
			if _, err := c.handle(&proto.Message{Action: proto.ActionNginxDeleteDir, Payload: payload}); err != nil {
				t.Fatalf("directory delete RPC: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(root, "sites", "new")); !os.IsNotExist(err) {
				t.Fatalf("directory still exists: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(outside, "keep.conf")); err != nil || string(data) != "keep" {
				t.Fatalf("directory deletion followed a symlink: %q %v", data, err)
			}
		})
	}
}

func TestNginxFileTreeLazyDepthEmptyAndLegacyCompatibility(t *testing.T) {
	for _, proxyType := range []string{"nginx", "crest"} {
		t.Run(proxyType, func(t *testing.T) {
			root := t.TempDir()
			deep := strings.TrimSuffix(strings.Repeat("sites/", 8), "/")
			webTestWrite(t, root, "main.conf", "main config")
			webTestWrite(t, root, deep+"/quoted'规则.conf", "deep config")
			webTestWrite(t, root, "hidden.jptmp", "incomplete")
			webTestWrite(t, root, ".jpup.zip", "incomplete archive")
			if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
				t.Fatal(err)
			}
			c := nginxTreeConnector(t, proxyType, root)
			files, out := nginxTreeFiles(t, c, "", 0)
			if len(files) != 3 || files[0].Name != "empty" || !files[0].IsDir || files[1].Name != "sites" || !files[1].IsDir || files[2].Name != "main.conf" {
				t.Fatalf("root was not a lazy tree with hidden upload artifacts: %#v", files)
			}
			if out["tree"] != true || out["dir"] != root || out["conf_dir"] != root || out["path"] != "" || out["limited"] != false {
				t.Fatalf("tree metadata: %#v", out)
			}
			files, _ = nginxTreeFiles(t, c, "empty", 0)
			if len(files) != 0 {
				t.Fatal("empty directory unexpectedly has children")
			}
			files, out = nginxTreeFiles(t, c, deep, 0)
			if len(files) != 1 || files[0].Name != deep+"/quoted'规则.conf" || !files[0].Editable || files[0].IsDir || out["conf_dir"] != root || out["path"] != deep {
				t.Fatalf("deep relative file lost: %#v %#v", files, out)
			}
			payload, _ := json.Marshal(proto.FilePathPayload{Tree: true, Path: deep})
			data, err := c.handle(&proto.Message{Action: proto.ActionNginxFiles, Payload: payload})
			if err != nil || !strings.Contains(string(data), `"tree":true`) || !strings.Contains(string(data), "quoted'规则.conf") {
				t.Fatalf("tree dispatch failed: %s %v", data, err)
			}
			legacy, err := c.NginxFiles()
			if err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(legacy)
			data, err = c.handle(&proto.Message{Action: proto.ActionNginxFiles})
			if err != nil || string(data) != string(want) || strings.Contains(string(data), `"tree"`) || strings.Contains(string(data), "quoted'规则.conf") {
				t.Fatalf("legacy flat/shallow listing changed: %s %v", data, err)
			}
			if _, err := c.handle(&proto.Message{Action: proto.ActionNginxFiles, Payload: json.RawMessage(`not-json`)}); err == nil {
				t.Fatal("invalid tree payload was ignored")
			}
		})
	}
}

func TestNginxFileTreeUsesResolvedConfigurationDirectory(t *testing.T) {
	for _, kind := range []string{"nginx-derived", "nginx-explicit", "crest-derived", "crest-explicit"} {
		t.Run(kind, func(t *testing.T) {
			base, unrelated := t.TempDir(), t.TempDir()
			root := filepath.Join(base, "configuration")
			webTestWrite(t, root, "correct.conf", "configuration root")
			webTestWrite(t, unrelated, "must-not-list.conf", "different root")
			c := testConnector(t, testSpec(t, unrelated))
			switch kind {
			case "nginx-derived":
				root = filepath.Join(base, "conf")
				webTestWrite(t, root, "correct.conf", "configuration root")
				c.cfg.Nginx = &NginxConfig{Type: "nginx", Prefix: base, Bin: filepath.Join(unrelated, "nginx")}
			case "nginx-explicit":
				c.cfg.Nginx = &NginxConfig{Type: "nginx", ConfDir: root, Prefix: unrelated, Bin: filepath.Join(unrelated, "nginx")}
			case "crest-derived":
				c.cfg.Nginx = &NginxConfig{Type: "crest", ConfFile: filepath.Join(root, "crest.yml"), Prefix: unrelated, Bin: filepath.Join(unrelated, "crest")}
			case "crest-explicit":
				c.cfg.Nginx = &NginxConfig{Type: "crest", ConfDir: root, ConfFile: filepath.Join(unrelated, "crest.yml"), Prefix: unrelated, Bin: filepath.Join(unrelated, "crest")}
			}
			files, out := nginxTreeFiles(t, c, "", 0)
			if len(files) != 1 || files[0].Name != "correct.conf" || out["conf_dir"] != root {
				t.Fatalf("tree used prefix/bin/web root instead of resolved config directory: %#v %#v", files, out)
			}
			if _, err := c.NginxFileTree(proto.FilePathPayload{Tree: true, Scope: "web"}); err == nil {
				t.Fatal("proxy tree accepted a service web scope")
			}
		})
	}
}

func TestNginxFileTreePaginationAndValidation(t *testing.T) {
	for _, proxyType := range []string{"nginx", "crest"} {
		t.Run(proxyType, func(t *testing.T) {
			root := t.TempDir()
			for i := 0; i < webTreeDirectoryLimit+7; i++ {
				webTestWrite(t, root, fmt.Sprintf("file-%04d.conf", i), "")
			}
			c := nginxTreeConnector(t, proxyType, root)
			first, out := nginxTreeFiles(t, c, "", 0)
			if len(first) != webTreeDirectoryLimit || out["limited"] != true || out["next_offset"] != webTreeDirectoryLimit || out["limit"] != webTreeDirectoryLimit {
				t.Fatalf("unbounded page or lost continuation: %d %#v", len(first), out)
			}
			second, out := nginxTreeFiles(t, c, "", webTreeDirectoryLimit)
			seen := map[string]bool{}
			for _, file := range append(first, second...) {
				if seen[file.Name] {
					t.Fatalf("duplicate across pages: %s", file.Name)
				}
				seen[file.Name] = true
			}
			if len(seen) != webTreeDirectoryLimit+7 || out["limited"] != false || out["next_offset"] != webTreeDirectoryLimit+7 {
				t.Fatalf("last page lost entries: %d %#v", len(seen), out)
			}
			for _, p := range []proto.FilePathPayload{{Path: "../outside"}, {Path: root}, {Path: `C:\outside`}, {Path: "file-0000.conf"}, {Offset: -1}, {Offset: webTreeMaxOffset + 1}} {
				if _, err := c.NginxFileTree(p); err == nil {
					t.Errorf("unsafe tree request accepted: %#v", p)
				}
			}
			files, _ := nginxTreeFiles(t, c, "", webTreeDirectoryLimit+100)
			if len(files) != 0 {
				t.Fatal("past-end page should be empty")
			}
		})
	}
}

func TestNginxFileTreeLinksMissingRootAndFileActions(t *testing.T) {
	for _, proxyType := range []string{"nginx", "crest"} {
		t.Run(proxyType, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			webTestWrite(t, root, "nested/edit.conf", "old config")
			webTestWrite(t, outside, "secret.conf", "outside")
			webTestWrite(t, root, "large.conf", strings.Repeat("x", maxEditSize+1))
			makePathTestSymlink(t, outside, filepath.Join(root, "outside-link"))
			makePathTestSymlink(t, filepath.Join(root, "nested"), filepath.Join(root, "inside-link"))
			makePathTestSymlink(t, filepath.Join(root, "nested", "edit.conf"), filepath.Join(root, "file-link.conf"))
			c := nginxTreeConnector(t, proxyType, root)
			files, _ := nginxTreeFiles(t, c, "", 0)
			links := 0
			for _, file := range files {
				if strings.Contains(file.Name, "link") {
					links++
					if !file.IsLink || file.IsDir || file.Editable {
						t.Fatalf("link was followed or marked editable: %#v", file)
					}
				}
				if file.Name == "large.conf" && file.Editable {
					t.Fatal("file larger than 1MiB was marked editable")
				}
			}
			if links != 3 {
				t.Fatalf("link entries were hidden: %d", links)
			}
			for _, path := range []string{"outside-link", "inside-link", "file-link.conf", "outside-link/secret.conf"} {
				if _, err := c.NginxFileTree(proto.FilePathPayload{Tree: true, Path: path}); err == nil {
					t.Errorf("tree expanded a link/file: %s", path)
				}
			}
			for _, path := range []string{"nested", "outside-link", "inside-link", "file-link.conf"} {
				p := proto.FilePathPayload{Path: path}
				if _, err := c.NginxDeleteFile(p); err == nil {
					t.Errorf("delete accepted directory or link: %s", path)
				}
				if _, err := c.NginxRead(p); err == nil {
					t.Errorf("read accepted directory or link: %s", path)
				}
				if _, err := os.Lstat(filepath.Join(root, path)); err != nil {
					t.Fatalf("refused item was removed: %s %v", path, err)
				}
			}
			if _, err := c.NginxRead(proto.FilePathPayload{Path: "large.conf"}); err == nil || !strings.Contains(err.Error(), "1MB") {
				t.Fatalf("online-read size limit changed: %v", err)
			}
			if _, err := c.NginxWrite(proto.WriteFilePayload{Path: "nested/edit.conf", Content: "new config"}); err != nil {
				t.Fatal(err)
			}
			if out, err := c.NginxRead(proto.FilePathPayload{Path: "nested/edit.conf"}); err != nil || out["content"] != "new config" {
				t.Fatalf("nested edit/read no longer works: %#v %v", out, err)
			}
			if _, err := c.NginxDeleteFile(proto.FilePathPayload{Path: "nested/edit.conf"}); err != nil {
				t.Fatal(err)
			}
			missing := nginxTreeConnector(t, proxyType, filepath.Join(t.TempDir(), "missing"))
			if _, err := missing.NginxFileTree(proto.FilePathPayload{Tree: true}); err == nil || !strings.Contains(err.Error(), "配置目录不存在") {
				t.Fatalf("missing configuration root appeared empty: %v", err)
			}
		})
	}
}

func TestNginxFileTreeConfiguredAliasPreservesDisplayRoot(t *testing.T) {
	root := t.TempDir()
	webTestWrite(t, root, "main.conf", "config")
	alias := filepath.Join(t.TempDir(), "configured-alias")
	makePathTestSymlink(t, root, alias)
	c := nginxTreeConnector(t, "nginx", alias)
	files, out := nginxTreeFiles(t, c, "", 0)
	if len(files) != 1 || files[0].Name != "main.conf" || out["conf_dir"] != alias || out["dir"] != alias {
		t.Fatalf("canonical filesystem root changed configured display path: %#v %#v", files, out)
	}
}

func TestNginxSetFailureKeepsCurrentConfigurationRoot(t *testing.T) {
	for _, proxyType := range []string{"nginx", "crest"} {
		t.Run(proxyType, func(t *testing.T) {
			oldRoot, newRoot := t.TempDir(), t.TempDir()
			webTestWrite(t, oldRoot, "original.conf", "old root")
			webTestWrite(t, newRoot, "different.conf", "new root")
			c := nginxTreeConnector(t, proxyType, oldRoot)
			before := c.nginxCfg()
			if err := os.Mkdir(c.paths.AgentConfig(), 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := c.NginxSet(NginxConfig{Type: proxyType, ConfDir: newRoot, Bin: filepath.Join(newRoot, proxyType)})
			if err == nil {
				t.Fatal("directory at agent.yaml did not fail persistence")
			}
			if c.nginxCfg() != before {
				t.Fatal("failed save published the candidate configuration")
			}
			files, out := nginxTreeFiles(t, c, "", 0)
			if out["conf_dir"] != oldRoot || len(files) != 1 || files[0].Name != "original.conf" {
				t.Fatalf("failed configuration save changed the active tree root: %#v %#v", files, out)
			}
			if _, err := c.NginxRead(proto.FilePathPayload{Path: "original.conf"}); err != nil {
				t.Fatalf("failed configuration save changed file operation root: %v", err)
			}
			c.cfg.Nginx = nil
			if _, err := c.NginxSet(NginxConfig{Type: proxyType, ConfDir: newRoot}); err == nil || c.nginxCfg() != nil {
				t.Fatal("failed first-time setup left a live configuration")
			}
		})
	}
}

func TestNginxSetSuccessPublishesPersistedConfiguration(t *testing.T) {
	root := t.TempDir()
	c := testConnector(t, nil)
	_, err := c.NginxSet(NginxConfig{Type: "nginx", ConfDir: "  " + root + "  ", Bin: filepath.Join(root, "not-installed")})
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := LoadAgentConfig(c.paths.AgentConfig())
	if err != nil {
		t.Fatal(err)
	}
	if c.nginxCfg().ConfDir != root || persisted.Nginx == nil || persisted.Nginx.ConfDir != root {
		t.Fatal("successful proxy configuration was not normalized and persisted")
	}
}

func TestNginxExecutablePathRejectsDirectory(t *testing.T) {
	root := t.TempDir()
	c := testConnector(t, nil)
	if _, err := c.NginxSet(NginxConfig{Type: "nginx", Bin: root, Prefix: root, ConfDir: root}); err == nil || !strings.Contains(err.Error(), "是目录") {
		t.Fatalf("saved a directory as nginx executable: %v", err)
	}
	if c.nginxCfg() != nil {
		t.Fatal("invalid nginx path changed configuration")
	}
	c.cfg.Nginx = &NginxConfig{Type: "nginx", Bin: root, Prefix: root, ConfDir: root}
	info, err := c.NginxGet()
	if err != nil {
		t.Fatal(err)
	}
	if info["bin_ok"] != false {
		t.Fatalf("directory was reported executable: %+v", info)
	}
	if _, err := c.NginxExec(proto.NginxExecPayload{Op: "test"}); err == nil || !strings.Contains(err.Error(), "是目录") {
		t.Fatalf("executed a directory or hid the path error: %v", err)
	}
	if runtime.GOOS != "windows" {
		file := filepath.Join(root, "nginx")
		if err := os.WriteFile(file, []byte("binary"), 0o644); err != nil {
			t.Fatal(err)
		}
		c.cfg.Nginx.Bin = file
		if _, err := c.NginxExec(proto.NginxExecPayload{Op: "test"}); err == nil || !strings.Contains(err.Error(), "没有执行权限") {
			t.Fatalf("non-executable file was accepted: %v", err)
		}
	}
}
