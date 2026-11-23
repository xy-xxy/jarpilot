package agent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractAgentUpgradeArchives(t *testing.T) {
	for _, format := range []string{"zip", "tgz", "gzip"} {
		t.Run(format, func(t *testing.T) {
			root := t.TempDir()
			archive := filepath.Join(root, "agent."+format)
			dst := filepath.Join(root, "agent-new")
			var encoded bytes.Buffer
			if format == "zip" {
				writer := zip.NewWriter(&encoded)
				file, err := writer.Create("jarpilot-agent-linux-amd64-0.62.10/jarpilot-agent")
				if err != nil {
					t.Fatal(err)
				}
				_, _ = file.Write([]byte("valid-agent-binary"))
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
			} else if format == "gzip" {
				gz := gzip.NewWriter(&encoded)
				_, _ = gz.Write([]byte("valid-agent-binary"))
				_ = gz.Close()
			} else {
				gz := gzip.NewWriter(&encoded)
				writer := tar.NewWriter(gz)
				data := []byte("valid-agent-binary")
				if err := writer.WriteHeader(&tar.Header{Name: "jarpilot-agent-linux-amd64-0.62.10/jarpilot-agent", Mode: 0o755, Size: int64(len(data))}); err != nil {
					t.Fatal(err)
				}
				_, _ = writer.Write(data)
				_ = writer.Close()
				_ = gz.Close()
			}
			if err := os.WriteFile(archive, encoded.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := extractAgentUpgrade(archive, dst, format, "jarpilot-agent"); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(dst)
			if err != nil || string(data) != "valid-agent-binary" {
				t.Fatalf("unpacked wrong binary: %q %v", data, err)
			}
		})
	}
}

func TestExtractAgentUpgradeRejectsMissingExecutable(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "wrong.zip")
	var encoded bytes.Buffer
	writer := zip.NewWriter(&encoded)
	file, _ := writer.Create("install.sh")
	_, _ = file.Write([]byte("wrong"))
	_ = writer.Close()
	if err := os.WriteFile(archive, encoded.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractAgentUpgrade(archive, filepath.Join(root, "new"), "zip", "jarpilot-agent"); err == nil {
		t.Fatal("archive without executable accepted")
	}
}
