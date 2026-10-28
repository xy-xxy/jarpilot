package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func TestFileDownloadChunksAndBoundaries(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	content := bytes.Repeat([]byte{0, 1, 2, 255, 10}, proto.MaxFileDownloadChunk/5+100)
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "data.bin"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.bin"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	makePathTestSymlink(t, filepath.Join(outside, "secret.bin"), filepath.Join(root, "assets", "linked.bin"))
	c := testConnector(t, testSpec(t, root))
	c.cfg.Nginx = &NginxConfig{Type: "nginx", Bin: filepath.Join(root, "nginx"), ConfDir: root}
	for _, read := range []struct {
		name string
		fn   func(proto.FileChunkPayload) (proto.FileChunkResult, error)
	}{
		{"service web", func(p proto.FileChunkPayload) (proto.FileChunkResult, error) {
			p.Scope = "web:0"
			return c.ReadServiceFileChunk("app", p)
		}},
		{"proxy", c.ReadNginxFileChunk},
	} {
		t.Run(read.name, func(t *testing.T) {
			p := proto.FileChunkPayload{Path: "assets/data.bin", Limit: proto.MaxFileDownloadChunk}
			first, err := read.fn(p)
			if err != nil || first.Size != int64(len(content)) || len(first.Data) != proto.MaxFileDownloadChunk || first.Revision == "" {
				t.Fatalf("first chunk: %+v %v", first, err)
			}
			p.Offset, p.Revision = int64(len(first.Data)), first.Revision
			second, err := read.fn(p)
			if err != nil || !bytes.Equal(append(first.Data, second.Data...), content) {
				t.Fatalf("downloaded bytes changed: %v", err)
			}
			p.Revision = "old revision"
			if _, err := read.fn(p); err == nil {
				t.Fatal("stale download continued")
			}
			for _, bad := range []proto.FileChunkPayload{
				{Path: "assets/linked.bin", Limit: 1024},
				{Path: "../outside/secret.bin", Limit: 1024},
				{Path: "assets", Limit: 1024},
				{Path: "assets/data.bin", Limit: proto.MaxFileDownloadChunk + 1},
				{Path: "assets/data.bin", Limit: 1024, Offset: -1},
			} {
				if _, err := read.fn(bad); err == nil {
					t.Fatalf("unsafe download accepted: %+v", bad)
				}
			}
		})
	}
	if _, err := c.ReadNginxFileChunk(proto.FileChunkPayload{Path: "assets/data.bin", Scope: "web:0", Limit: 1024}); err == nil {
		t.Fatal("proxy download accepted a service scope")
	}
}
