package agent

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"jarpilot/internal/proto"
)

func TestForwardFileUploadWithoutServerURL(t *testing.T) {
	content := []byte("forward upload contents")
	sha := fmt.Sprintf("%x", sha256.Sum256(content))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prefix/api/files/0123456789abcdef.bin" || r.Header.Get("X-JarPilot-Token") != "test-token" {
			http.Error(w, "bad download request", http.StatusUnauthorized)
			return
		}
		w.Write(content)
	}))
	defer srv.Close()
	spec := testSpec(t)
	c := testConnector(t, spec)
	c.cfg.ServerURL = ""
	c.cfg.Token = "test-token"
	p := proto.PutFilePayload{FileID: "0123456789abcdef.bin", SHA256: sha, Path: "settings.yml", DownloadBaseURL: srv.URL + "/prefix/"}
	if _, err := c.PutFile(spec.Name, p); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(filepath.Dir(spec.JarPath), p.Path))
	if err != nil || string(got) != string(content) {
		t.Fatalf("uploaded contents = %q, %v", got, err)
	}
	// A corrupted transfer must leave the previously deployed file unchanged.
	p.SHA256 = strings.Repeat("0", 64)
	if _, err := c.PutFile(spec.Name, p); err == nil {
		t.Fatal("bad checksum accepted")
	}
	got, err = os.ReadFile(filepath.Join(filepath.Dir(spec.JarPath), p.Path))
	if err != nil || string(got) != string(content) {
		t.Fatalf("failed upload changed target: %q, %v", got, err)
	}
}

func TestDownloadFallbackAndRedirectProtection(t *testing.T) {
	var leaked int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&leaked, 1)
	}))
	defer destination.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer srv.Close()
	c := &Connector{cfg: &AgentConfig{ServerURL: srv.URL, Token: "secret"}}
	dst := filepath.Join(t.TempDir(), "download")
	if err := c.downloadFile("0123456789abcdef.bin", dst, ""); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("redirect should be rejected: %v", err)
	}
	if atomic.LoadInt32(&leaked) != 0 {
		t.Fatal("redirect destination received a request")
	}
	c.cfg.ServerURL = ""
	if err := c.downloadFile("0123456789abcdef.bin", dst, ""); err == nil || !strings.Contains(err.Error(), "缺少") {
		t.Fatalf("missing URL error = %v", err)
	}
}
