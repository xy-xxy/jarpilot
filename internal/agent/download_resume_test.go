package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResumableDownloadContinuesAfterDropAndStall(t *testing.T) {
	want := make([]byte, 3<<20)
	rand.New(rand.NewSource(4)).Read(want)
	sum := sha256.Sum256(want)
	source := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(source, want, 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var ranges []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-JarPilot-Token") != "tok" {
			http.Error(w, "token", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		attempt := len(ranges)
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		switch attempt {
		case 0: // send part of the body, then drop the connection
			w.Header().Set("Content-Length", "3145728")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(want[:1<<20])
			w.(http.Flusher).Flush()
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
		case 1: // accept the resume, then stall without sending data
			w.Header().Set("Content-Range", "bytes 1048576-3145727/3145728")
			w.Header().Set("Content-Length", "2097152")
			w.WriteHeader(http.StatusPartialContent)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			http.ServeFile(w, r, source)
		}
	}))
	defer server.Close()
	oldStall, oldDelay := downloadStallTimeout, downloadRetryDelay
	downloadStallTimeout, downloadRetryDelay = 200*time.Millisecond, 10*time.Millisecond
	defer func() { downloadStallTimeout, downloadRetryDelay = oldStall, oldDelay }()

	dst := filepath.Join(t.TempDir(), "out.bin")
	err := resumableDownload(context.Background(), server.Client(), server.URL+"/api/files/x", "tok", dst, hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, want) {
		t.Fatal("resumed download differs from source")
	}
	if len(ranges) != 3 || ranges[0] != "" || ranges[1] != "bytes=1048576-" || ranges[2] != "bytes=1048576-" {
		t.Fatalf("Range headers = %q, want initial full request then resume", ranges)
	}
}

func TestResumableDownloadRestartsWithoutRangeSupport(t *testing.T) {
	want := bytes.Repeat([]byte("jarpilot"), 256<<10)
	sum := sha256.Sum256(want)
	var mu sync.Mutex
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		first := attempts == 1
		mu.Unlock()
		w.Header().Set("Content-Length", "2097152")
		w.WriteHeader(http.StatusOK) // ignores Range entirely
		if first {
			_, _ = w.Write(want[:300000])
			w.(http.Flusher).Flush()
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		_, _ = w.Write(want)
	}))
	defer server.Close()
	oldDelay := downloadRetryDelay
	downloadRetryDelay = 10 * time.Millisecond
	defer func() { downloadRetryDelay = oldDelay }()
	dst := filepath.Join(t.TempDir(), "out.bin")
	if err := resumableDownload(context.Background(), server.Client(), server.URL, "tok", dst, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, want) {
		t.Fatal("restarted download differs from source")
	}
}

func TestResumableDownloadStopsOnHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "token", http.StatusUnauthorized)
	}))
	defer server.Close()
	err := resumableDownload(context.Background(), server.Client(), server.URL, "bad", filepath.Join(t.TempDir(), "out"), "")
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("err = %v, want HTTP 401 without retries", err)
	}
}
