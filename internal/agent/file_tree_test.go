package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func treeFiles(t *testing.T, c *Connector, path string) ([]proto.FileInfo, map[string]any) {
	t.Helper()
	out, err := c.ListFileTree("app", proto.FilePathPayload{Scope: "web:0", Path: path, Tree: true})
	if err != nil {
		t.Fatal(err)
	}
	return out["files"].([]proto.FileInfo), out
}

func TestFileTreeLazyDepthAndEmptyDirectories(t *testing.T) {
	root := t.TempDir()
	c := testConnector(t, testSpec(t, root))
	deep := strings.TrimSuffix(strings.Repeat("level/", 9), "/")
	for _, path := range []string{"empty", deep} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(path)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(deep), "quoted'file.js"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, out := treeFiles(t, c, "")
	if len(files) != 2 || !files[0].IsDir || files[0].Name != "empty" || out["tree"] != true {
		t.Fatalf("root should only contain its direct directories: %#v %#v", files, out)
	}
	files, _ = treeFiles(t, c, "empty")
	if len(files) != 0 {
		t.Fatalf("empty directory has children: %#v", files)
	}
	files, _ = treeFiles(t, c, deep)
	if len(files) != 1 || files[0].Name != deep+"/quoted'file.js" || files[0].IsDir || !files[0].Editable {
		t.Fatalf("deep file missing or lost its full relative path: %#v", files)
	}
	payload, _ := json.Marshal(proto.FilePathPayload{Scope: "web:0", Path: deep, Tree: true})
	data, err := c.handle(&proto.Message{Action: proto.ActionListFiles, Name: "app", Payload: payload})
	if err != nil || !strings.Contains(string(data), `"tree":true`) || !strings.Contains(string(data), "quoted'file.js") {
		t.Fatalf("tree RPC did not reach directory listing: %s %v", data, err)
	}
	legacy, err := c.ListFiles("app", "web:0")
	if err != nil || len(legacy) != 0 {
		t.Fatalf("legacy shallow flat listing changed: %#v %v", legacy, err)
	}
}

func TestFileTreePaginationAndValidation(t *testing.T) {
	root := t.TempDir()
	c := testConnector(t, testSpec(t, root))
	for i := 0; i < webTreeDirectoryLimit+7; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%04d.txt", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	first, out := treeFiles(t, c, "")
	if len(first) != webTreeDirectoryLimit || out["limited"] != true || out["next_offset"] != webTreeDirectoryLimit {
		t.Fatalf("first page is not bounded or misses continuation: %d %#v", len(first), out)
	}
	out, err := c.ListFileTree("app", proto.FilePathPayload{Scope: "web", Tree: true, Offset: webTreeDirectoryLimit})
	if err != nil {
		t.Fatal(err)
	}
	second := out["files"].([]proto.FileInfo)
	seen := map[string]bool{}
	for _, file := range append(first, second...) {
		if seen[file.Name] {
			t.Fatalf("duplicate across pages: %s", file.Name)
		}
		seen[file.Name] = true
	}
	if len(seen) != webTreeDirectoryLimit+7 || out["limited"] != false {
		t.Fatalf("remaining page was lost: %d %#v", len(seen), out)
	}
	if _, err := c.ListFileTree("app", proto.FilePathPayload{Scope: "", Tree: true}); err != nil {
		t.Fatalf("JAR 配置目录树应允许空 scope: %v", err)
	}
	for _, p := range []proto.FilePathPayload{
		{Scope: "web:-1", Tree: true}, {Scope: "web:9", Tree: true}, {Scope: "web", Path: "../outside", Tree: true},
		{Scope: "web", Path: root, Tree: true}, {Scope: "web", Offset: -1, Tree: true}, {Scope: "web", Offset: webTreeMaxOffset + 1, Tree: true},
	} {
		if _, err := c.ListFileTree("app", p); err == nil {
			t.Errorf("unsafe tree request accepted: %#v", p)
		}
	}
}

func TestFileTreeLinksAndMissingRoot(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	c := testConnector(t, testSpec(t, root, filepath.Join(root, "not-created")))
	makePathTestSymlink(t, outside, filepath.Join(root, "outside-link"))
	files, _ := treeFiles(t, c, "")
	if len(files) != 1 || !files[0].IsLink || files[0].IsDir || files[0].Editable {
		t.Fatalf("link should be visible and non-editable, without following: %#v", files)
	}
	if _, err := c.ListFileTree("app", proto.FilePathPayload{Scope: "web:0", Path: "outside-link", Tree: true}); err == nil {
		t.Fatal("tree followed an escaping directory link")
	}
	out, err := c.ListFileTree("app", proto.FilePathPayload{Scope: "web:1", Tree: true})
	if err != nil || len(out["files"].([]proto.FileInfo)) != 0 {
		t.Fatalf("first deployment root should be an empty tree: %#v %v", out, err)
	}
}
