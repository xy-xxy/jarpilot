package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

const testControlFileID = "0123456789abcdef.bin"

func controlSHA(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func chunkResponse(t *testing.T, req *proto.Message, content []byte) *proto.Message {
	t.Helper()
	var p proto.FileChunkRequest
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		t.Fatal(err)
	}
	end := p.Offset + proto.FileChunkSize
	if end > int64(len(content)) {
		end = int64(len(content))
	}
	chunk := proto.FileChunk{TransferID: p.TransferID, FileID: p.FileID, Offset: p.Offset,
		Data: content[p.Offset:end], EOF: end == int64(len(content))}
	b, err := json.Marshal(chunk)
	if err != nil {
		t.Fatal(err)
	}
	return &proto.Message{Type: proto.TypeFileResponse, ID: req.ID, OK: true, Data: b}
}

func TestControlFileDownload(t *testing.T) {
	for _, size := range []int{0, 1, proto.FileChunkSize, 2*proto.FileChunkSize + 7} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			content := bytes.Repeat([]byte{0xa5}, size)
			var client *controlFileClient
			requests := 0
			client = newControlFileClient(func(req *proto.Message) error {
				requests++
				response := chunkResponse(t, req, content)
				client.deliver(response)
				client.deliver(response) // Duplicate replies must neither block nor panic.
				return nil
			})
			defer client.close()
			dst := filepath.Join(t.TempDir(), "file")
			if err := client.download(testControlFileID, dst, controlSHA(content), int64(size), "transfer"); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("downloaded bytes mismatch: %v", err)
			}
			wantRequests := (size + proto.FileChunkSize - 1) / proto.FileChunkSize
			if wantRequests == 0 {
				wantRequests = 1
			}
			if requests != wantRequests || len(client.pending) != 0 {
				t.Fatalf("requests=%d pending=%d", requests, len(client.pending))
			}
		})
	}
}

func TestControlFileDownloadRequestsChunksConcurrently(t *testing.T) {
	// Enough chunks for the tuner to grow past its first two requests: the
	// workers it adds look for work every 50 ms, and with only a few chunks the
	// first two took the rest before them.
	content := bytes.Repeat([]byte("x"), 20*proto.FileChunkSize+7)
	var client *controlFileClient
	var active, peak int32
	client = newControlFileClient(func(req *proto.Message) error {
		response := chunkResponse(t, req, content)
		current := atomic.AddInt32(&active, 1)
		for {
			old := atomic.LoadInt32(&peak)
			if current <= old || atomic.CompareAndSwapInt32(&peak, old, current) {
				break
			}
		}
		go func() {
			time.Sleep(50 * time.Millisecond)
			atomic.AddInt32(&active, -1)
			client.deliver(response)
		}()
		return nil
	})
	defer client.close()
	dst := filepath.Join(t.TempDir(), "parallel")
	if err := client.download(testControlFileID, dst, controlSHA(content), int64(len(content)), "transfer"); err != nil {
		t.Fatal(err)
	}
	if peak < 4 {
		t.Fatalf("chunks were serialized: peak=%d", peak)
	}
	stored, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(stored, content) {
		t.Fatalf("parallel download differs: %v", err)
	}
}

func TestControlFileRejectsInvalidChunks(t *testing.T) {
	content := []byte("abc")
	for _, tt := range []struct {
		name   string
		mutate func(*proto.FileChunk)
	}{
		{"transfer", func(c *proto.FileChunk) { c.TransferID = "other" }},
		{"file", func(c *proto.FileChunk) { c.FileID = "ffffffffffffffff.bin" }},
		{"offset", func(c *proto.FileChunk) { c.Offset = -1 }},
		{"oversize chunk", func(c *proto.FileChunk) { c.Data = make([]byte, proto.FileChunkSize+1) }},
		{"exceeds file size", func(c *proto.FileChunk) { c.Data = []byte("abcd") }},
		{"empty without EOF", func(c *proto.FileChunk) { c.Data = nil; c.EOF = false }},
		{"early EOF", func(c *proto.FileChunk) { c.Data = []byte("a") }},
		{"missing EOF", func(c *proto.FileChunk) { c.EOF = false }},
		{"checksum", func(c *proto.FileChunk) { c.Data = []byte("bad") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var client *controlFileClient
			client = newControlFileClient(func(req *proto.Message) error {
				response := chunkResponse(t, req, content)
				var chunk proto.FileChunk
				if err := json.Unmarshal(response.Data, &chunk); err != nil {
					t.Fatal(err)
				}
				tt.mutate(&chunk)
				response.Data, _ = json.Marshal(chunk)
				client.deliver(response)
				return nil
			})
			defer client.close()
			dst := filepath.Join(t.TempDir(), "file")
			if err := client.download(testControlFileID, dst, controlSHA(content), int64(len(content)), "transfer"); err == nil {
				t.Fatal("invalid chunk accepted")
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatalf("partial file was retained: %v", err)
			}
			if len(client.pending) != 0 {
				t.Fatal("pending request leaked")
			}
		})
	}
}

func TestControlFileRejectsInvalidMetadata(t *testing.T) {
	for _, tt := range []struct {
		name, file, sha, transfer string
		size                      int64
	}{
		{"file", "../file", controlSHA(nil), "x", 0},
		{"transfer", testControlFileID, controlSHA(nil), "", 0},
		{"sha missing", testControlFileID, "", "x", 0},
		{"sha invalid", testControlFileID, strings.Repeat("z", 64), "x", 0},
		{"size negative", testControlFileID, controlSHA(nil), "x", -1},
		{"size excessive", testControlFileID, controlSHA(nil), "x", proto.MaxFileSize + 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := newControlFileClient(func(*proto.Message) error { t.Fatal("invalid metadata sent"); return nil })
			defer client.close()
			if err := client.download(tt.file, filepath.Join(t.TempDir(), "file"), tt.sha, tt.size, tt.transfer); err == nil {
				t.Fatal("invalid metadata accepted")
			}
		})
	}
}

func TestControlFileFailureCleanup(t *testing.T) {
	for _, mode := range []string{"send", "server", "json", "chunk timeout", "total timeout", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			var client *controlFileClient
			var late *proto.Message
			client = newControlFileClient(func(req *proto.Message) error {
				late = chunkResponse(t, req, []byte("a"))
				switch mode {
				case "send":
					return errors.New("send failed")
				case "server":
					client.deliver(&proto.Message{ID: req.ID, Error: "denied"})
				case "json":
					client.deliver(&proto.Message{ID: req.ID, OK: true, Data: json.RawMessage("{")})
				case "disconnect":
					client.close()
				}
				return nil
			})
			defer client.close()
			if mode == "chunk timeout" {
				client.chunkTimeout = time.Millisecond
			}
			dst := filepath.Join(t.TempDir(), "file")
			var err error
			if mode == "total timeout" {
				err = client.downloadWithTimeout(testControlFileID, dst, controlSHA([]byte("a")), 1, "transfer", time.Millisecond, client.chunkTimeout, 0)
			} else {
				err = client.download(testControlFileID, dst, controlSHA([]byte("a")), 1, "transfer")
			}
			if err == nil {
				t.Fatal("failed transfer succeeded")
			}
			if late != nil {
				client.deliver(late)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatalf("partial file was retained: %v", err)
			}
			if len(client.pending) != 0 {
				t.Fatal("pending request leaked")
			}
		})
	}
}

func TestControlFileSessionIsolationAndClose(t *testing.T) {
	requests := make(chan *proto.Message, 2)
	first := newControlFileClient(func(req *proto.Message) error { requests <- req; return nil })
	second := newControlFileClient(func(req *proto.Message) error { requests <- req; return nil })
	defer first.close()
	defer second.close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, client := range []*controlFileClient{first, second} {
		wg.Add(1)
		go func(f *controlFileClient) {
			defer wg.Done()
			_, err := f.request(ctx, proto.FileChunkRequest{})
			errs <- err
		}(client)
	}
	<-requests
	<-requests
	first.close()
	first.close()
	if err := <-errs; err == nil {
		t.Fatal("closed session did not fail")
	}
	second.mu.Lock()
	if len(second.pending) != 1 {
		t.Error("closing one session affected another")
	}
	second.mu.Unlock()
	second.close()
	wg.Wait()
	if err := <-errs; err == nil {
		t.Fatal("closed session did not fail")
	}
}

func TestUpgradeFileDownloadUsesLongerChunkWait(t *testing.T) {
	var client *controlFileClient
	client = newControlFileClient(func(req *proto.Message) error {
		response := chunkResponse(t, req, []byte("a"))
		go func() {
			time.Sleep(25 * time.Millisecond)
			client.deliver(response)
		}()
		return nil
	})
	defer client.close()
	client.chunkTimeout = time.Millisecond // ordinary transfer would fail
	dst := filepath.Join(t.TempDir(), "agent.bin")
	if err := client.downloadUpgrade(testControlFileID, dst, controlSHA([]byte("a")), 1, "transfer"); err != nil {
		t.Fatalf("weak-link upgrade transfer failed: %v", err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "a" {
		t.Fatalf("downloaded upgrade contents: %q %v", data, err)
	}
}

func TestUpgradeFileDownloadRetriesTimedOutChunkAtSameOffset(t *testing.T) {
	var client *controlFileClient
	var requests []proto.FileChunkRequest
	client = newControlFileClient(func(req *proto.Message) error {
		var p proto.FileChunkRequest
		if err := json.Unmarshal(req.Payload, &p); err != nil {
			return err
		}
		requests = append(requests, p)
		if len(requests) == 2 {
			client.deliver(chunkResponse(t, req, []byte("a")))
		}
		return nil
	})
	defer client.close()
	dst := filepath.Join(t.TempDir(), "agent.bin")
	err := client.downloadWithTimeout(testControlFileID, dst, controlSHA([]byte("a")), 1, "transfer", time.Second, 10*time.Millisecond, 2)
	if err != nil || len(requests) != 2 || requests[0].Offset != requests[1].Offset {
		t.Fatalf("retry: %v requests=%+v", err, requests)
	}
}

func TestControlFileNeverFallsBackToHTTP(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { atomic.AddInt32(&hits, 1) }))
	defer srv.Close()
	c := testConnector(t, nil)
	c.cfg.ServerURL = srv.URL
	dst := filepath.Join(t.TempDir(), "file")
	if err := c.downloadPayload(testControlFileID, dst, controlSHA(nil), 0, "transfer", srv.URL); err == nil {
		t.Fatal("missing session was accepted")
	}
	want := errors.New("session failed")
	downloader := func(string, string, string, int64, string) error { return want }
	if err := c.downloadPayload(testControlFileID, dst, controlSHA(nil), 0, "transfer", srv.URL, downloader); !errors.Is(err, want) {
		t.Fatalf("unexpected error: %v", err)
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatal("control transfer fell back to HTTP")
	}
}

func TestControlFileDownloaderReachesEveryUploadAction(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	c.cfg.ServerURL = ""
	c.cfg.Nginx = &NginxConfig{ConfDir: t.TempDir()}
	want := errors.New("session downloader reached")
	for _, tt := range []struct {
		name, action string
		payload      any
	}{
		{"jar", proto.ActionUpdateJar, proto.UpdateJarPayload{}},
		{"file", proto.ActionPutFile, proto.PutFilePayload{Path: "app.conf"}},
		{"archive", proto.ActionPutFile, proto.PutFilePayload{Extract: true}},
		{"nginx file", proto.ActionNginxPutFile, proto.PutFilePayload{Path: "nginx.conf"}},
		{"nginx archive", proto.ActionNginxPutFile, proto.PutFilePayload{Extract: true}},
		{"nginx subdirectory archive", proto.ActionNginxPutFile, proto.PutFilePayload{Path: "nested", Extract: true}},
		{"jdk", proto.ActionJdkInstall, proto.JdkInstallPayload{Name: "jdk-test", Format: "zip"}},
		{"nacos", proto.ActionNacosInstall, proto.NacosInstallPayload{Name: "nacos-test", Major: 2, Format: "zip", Port: 8848, MemoryMB: 512}},
		{"binary service", proto.ActionBinaryServiceInstall, proto.BinaryServiceInstallPayload{Name: "redis-test", Kind: "redis", Bind: "127.0.0.1", Port: 6379, Size: 123}},
		{"agent", proto.ActionAgentUpdate, proto.PutFilePayload{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.payload)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			payload["file_id"], payload["sha256"], payload["size"], payload["transfer_id"] = testControlFileID, controlSHA(nil), 123, "transfer"
			raw, err = json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			called := false
			downloader := func(fileID, dst, sha string, size int64, transfer string) error {
				called = true
				if fileID != testControlFileID || dst == "" || sha != controlSHA(nil) || size != 123 || transfer != "transfer" {
					t.Fatalf("download metadata changed: %q %q %q %d %q", fileID, dst, sha, size, transfer)
				}
				return want
			}
			_, err = c.handle(&proto.Message{Action: tt.action, Name: spec.Name, Payload: raw}, downloader)
			if !called || !errors.Is(err, want) {
				t.Fatalf("downloader not forwarded: called=%v err=%v", called, err)
			}
		})
	}
}

func TestTCPSessionFileTransferWithoutHTTP(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	c.cfg.ServerURL = ""
	agentConn, serverConn := net.Pipe()
	defer agentConn.Close()
	defer serverConn.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.runTCPSession(agentConn, bufio.NewReader(agentConn), [32]byte{}, false, false)
	}()
	defer func() {
		serverConn.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("TCP session did not stop")
		}
	}()
	serverConn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := json.NewDecoder(serverConn)
	writer := json.NewEncoder(serverConn)
	var registration, status proto.Message
	if err := reader.Decode(&registration); err != nil {
		t.Fatal(err)
	}
	if registration.Node == nil || !registration.Node.ControlFiles || !registration.Node.ServiceConsole || !registration.Node.MachineEnv {
		t.Fatal("forward TCP capabilities not advertised")
	}
	if err := reader.Decode(&status); err != nil || status.Type != proto.TypeStatus {
		t.Fatalf("initial status: %v", err)
	}
	content := bytes.Repeat([]byte("x"), 2*proto.FileChunkSize+7)
	p := proto.PutFilePayload{FileID: testControlFileID, SHA256: controlSHA(content), Size: int64(len(content)), TransferID: "put-1", Path: "settings.yml"}
	payload, _ := json.Marshal(p)
	if err := writer.Encode(&proto.Message{Type: proto.TypeReq, ID: "put-1", Action: proto.ActionPutFile, Name: spec.Name, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	chunks := 0
	listDone, fileDone := false, false
	for !listDone || !fileDone {
		var message proto.Message
		if err := reader.Decode(&message); err != nil {
			t.Fatal(err)
		}
		switch message.Type {
		case proto.TypeFileRequest:
			chunks++
			if chunks == 1 {
				if err := writer.Encode(&proto.Message{Type: proto.TypeReq, ID: "list-1", Action: proto.ActionList}); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Encode(chunkResponse(t, &message, content)); err != nil {
				t.Fatal(err)
			}
		case proto.TypeResp:
			if !message.OK {
				t.Fatalf("operation failed: %s", message.Error)
			}
			if message.ID == "list-1" {
				listDone = true
			}
			if message.ID == "put-1" {
				fileDone = true
			}
		}
	}
	if chunks != 3 {
		t.Fatalf("chunks=%d, want 3", chunks)
	}
	got, err := os.ReadFile(filepath.Join(filepath.Dir(spec.JarPath), p.Path))
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("file content mismatch: %v", err)
	}
}

// pausedReply is how the Server answers while the distribution is paused.
func pausedReply(t *testing.T, req *proto.Message, change func(*proto.FileChunk)) *proto.Message {
	t.Helper()
	var p proto.FileChunkRequest
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		t.Fatal(err)
	}
	chunk := proto.FileChunk{TransferID: p.TransferID, FileID: p.FileID, Offset: p.Offset, Paused: true, RetryAfterMS: 100}
	if change != nil {
		change(&chunk)
	}
	b, err := json.Marshal(chunk)
	if err != nil {
		t.Fatal(err)
	}
	return &proto.Message{Type: proto.TypeFileResponse, ID: req.ID, OK: true, Data: b}
}

// A paused distribution is waited out, for longer than the whole transfer may
// take: it uses up no retry, leaves the number of requests in flight alone,
// and every chunk still arrives once.
func TestControlFilePausedDistributionIsWaitedOut(t *testing.T) {
	content := make([]byte, 12*proto.FileChunkSize+7)
	for i := range content {
		content[i] = byte(i >> 13)
	}
	const limit = 600 * time.Millisecond
	for _, sequential := range []bool{false, true} {
		var mu sync.Mutex
		var client *controlFileClient
		var pausedAt time.Time
		served, held, workersBefore, workersAfter := map[int64]int{}, 0, 0, 0
		client = newControlFileClient(func(req *proto.Message) error {
			var p proto.FileChunkRequest
			if err := json.Unmarshal(req.Payload, &p); err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			if len(served) == 4 && pausedAt.IsZero() {
				pausedAt, workersBefore = time.Now(), p.Concurrency
			}
			if !pausedAt.IsZero() && time.Since(pausedAt) < limit+300*time.Millisecond {
				held++
				client.deliver(pausedReply(t, req, nil))
				return nil
			}
			if !pausedAt.IsZero() && workersAfter == 0 {
				workersAfter = p.Concurrency
			}
			served[p.Offset]++
			client.deliver(chunkResponse(t, req, content))
			return nil
		})
		dst := filepath.Join(t.TempDir(), "file")
		var err error
		if sequential {
			err = downloadSysPkgControlFile(client, testControlFileID, dst, "", int64(len(content)), "transfer")
		} else {
			// No retries at all: a paused reply must not count as one.
			err = client.downloadWithTimeout(testControlFileID, dst, controlSHA(content), int64(len(content)), "transfer", limit, time.Second, 0)
		}
		client.close()
		if err != nil {
			t.Fatalf("sequential=%v: %v", sequential, err)
		}
		if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, content) {
			t.Fatalf("sequential=%v: file differs: %v", sequential, err)
		}
		if len(served) != 13 || held < 3 {
			t.Fatalf("sequential=%v: %d chunks served, %d requests held", sequential, len(served), held)
		}
		for offset, times := range served {
			if times != 1 {
				t.Fatalf("sequential=%v: chunk at %d served %d times", sequential, offset, times)
			}
		}
		if workersAfter < workersBefore {
			t.Fatalf("sequential=%v: the pause lowered the requests in flight from %d to %d", sequential, workersBefore, workersAfter)
		}
	}
}

// Time not spent paused still runs out.
func TestControlFileTimeLimitCountsActiveTimeOnly(t *testing.T) {
	started := time.Now()
	const limit, pause = 400 * time.Millisecond, 600 * time.Millisecond
	var client *controlFileClient
	client = newControlFileClient(func(req *proto.Message) error {
		var p proto.FileChunkRequest
		if err := json.Unmarshal(req.Payload, &p); err != nil {
			return err
		}
		switch {
		case time.Since(started) < pause:
			client.deliver(pausedReply(t, req, nil))
		case p.Offset == 0:
			client.deliver(chunkResponse(t, req, make([]byte, 2*proto.FileChunkSize)))
		} // the second chunk never comes
		return nil
	})
	defer client.close()
	dst := filepath.Join(t.TempDir(), "file")
	err := client.downloadWithTimeout(testControlFileID, dst, controlSHA(make([]byte, 2*proto.FileChunkSize)), 2*proto.FileChunkSize, "transfer", limit, time.Minute, 2)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("transfer out of time: %v", err)
	}
	if elapsed := time.Since(started); elapsed < pause+limit-150*time.Millisecond || elapsed > pause+limit+time.Second {
		t.Fatalf("a limit of %v, paused for %v, ran out after %v", limit, pause, elapsed)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("partial file was retained: %v", err)
	}
}

// Whatever ends the transfer while it is paused ends it at the next request
// at the latest, and leaves no file behind.
func TestControlFileEndsWhilePaused(t *testing.T) {
	content := bytes.Repeat([]byte("x"), 3*proto.FileChunkSize)
	for _, mode := range []string{"ended", "disconnect", "other transfer", "other file", "other offset"} {
		t.Run(mode, func(t *testing.T) {
			var client *controlFileClient
			var requests int32
			client = newControlFileClient(func(req *proto.Message) error {
				n := atomic.AddInt32(&requests, 1)
				switch {
				case mode == "ended" && n > 6:
					client.deliver(&proto.Message{Type: proto.TypeFileResponse, ID: req.ID, Error: "文件传输授权不存在或已过期"})
				case mode == "disconnect" && n == 2:
					client.deliver(pausedReply(t, req, func(c *proto.FileChunk) { c.RetryAfterMS = 2000 }))
					time.AfterFunc(50*time.Millisecond, client.close)
				default:
					client.deliver(pausedReply(t, req, func(c *proto.FileChunk) {
						switch mode {
						case "disconnect":
							c.RetryAfterMS = 2000
						case "other transfer":
							c.TransferID = "other"
						case "other file":
							c.FileID = "ffffffffffffffff.bin"
						case "other offset":
							c.Offset++
						}
					}))
				}
				return nil
			})
			defer client.close()
			dst := filepath.Join(t.TempDir(), "file")
			started := time.Now()
			err := client.download(testControlFileID, dst, controlSHA(content), int64(len(content)), "transfer")
			if err == nil || mode == "ended" && !strings.Contains(err.Error(), "授权") {
				t.Fatalf("transfer ended while paused returned %v", err)
			}
			if elapsed := time.Since(started); elapsed > 1500*time.Millisecond {
				t.Fatalf("ended only after %v", elapsed)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatalf("partial file was retained: %v", err)
			}
		})
	}
	for ms, want := range map[int]time.Duration{0: 500 * time.Millisecond, -1: 500 * time.Millisecond, 1: 100 * time.Millisecond, 700: 700 * time.Millisecond, 1 << 30: 2 * time.Second} {
		if got := pausedRetryDelay(ms); got != want {
			t.Fatalf("retry after %d ms waits %v, want %v", ms, got, want)
		}
	}
}

// The Server tells only Agents that report the capability about a pause.
func TestAgentReportsTransferPauseWithControlFiles(t *testing.T) {
	c := testConnector(t, nil)
	if !c.nodeInfo(true).TransferPause || c.nodeInfo(false).TransferPause {
		t.Fatal("transfer_pause does not follow control_files")
	}
}
