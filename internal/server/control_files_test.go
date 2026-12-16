package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestControlFileGrants(t *testing.T) {
	dir := t.TempDir()
	id := "0123456789abcdef.bin"
	contents := bytes.Repeat([]byte("abcdef"), 100000)
	if err := os.WriteFile(filepath.Join(dir, id), contents, 0o600); err != nil {
		t.Fatal(err)
	}
	ac := &agentConn{}
	var transferred int64
	token, cleanup, err := ac.allowFile(dir, id, int64(len(contents)), time.Minute, func(bytes int64) bool { transferred = bytes; return true })
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ac.setFileChunkLimit(token, proto.AgentUpgradeChunkSize)
	request := func(conn *agentConn, transfer, file string, offset int64) *proto.Message {
		data, _ := json.Marshal(proto.FileChunkRequest{TransferID: transfer, FileID: file, Offset: offset})
		return conn.fileResponse(&proto.Message{ID: "1", Payload: data})
	}
	var got []byte
	for offset := int64(0); ; {
		r := request(ac, token, id, offset)
		if !r.OK {
			t.Fatal(r.Error)
		}
		var chunk proto.FileChunk
		if err := json.Unmarshal(r.Data, &chunk); err != nil {
			t.Fatal(err)
		}
		if chunk.Offset != offset || int64(len(chunk.Data)) > proto.AgentUpgradeChunkSize {
			t.Fatalf("bad chunk: offset=%d size=%d", chunk.Offset, len(chunk.Data))
		}
		got = append(got, chunk.Data...)
		offset += int64(len(chunk.Data))
		if chunk.EOF {
			break
		}
	}
	if !bytes.Equal(got, contents) {
		t.Fatal("file contents changed")
	}
	if transferred != int64(len(contents)) {
		t.Fatalf("file progress stopped at %d/%d", transferred, len(contents))
	}
	for _, tc := range []struct {
		name        string
		conn        *agentConn
		token, file string
		offset      int64
	}{
		{"other connection", &agentConn{}, token, id, 0},
		{"other operation", ac, "other", id, 0},
		{"other file", ac, token, "fedcba9876543210.bin", 0},
		{"negative offset", ac, token, id, -1},
		{"past end", ac, token, id, int64(len(contents)) + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if request(tc.conn, tc.token, tc.file, tc.offset).OK {
				t.Fatal("unauthorized read accepted")
			}
		})
	}
	cleanup()
	if request(ac, token, id, 0).OK {
		t.Fatal("read after completion accepted")
	}
	token, cleanup, err = ac.allowFile(dir, id, int64(len(contents)), -time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if request(ac, token, id, 0).OK {
		t.Fatal("expired read accepted")
	}
	cleanup()
	token, cleanup, err = ac.allowFile(dir, id, int64(len(contents)), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ac.closeFiles()
	if request(ac, token, id, 0).OK {
		t.Fatal("read after disconnect accepted")
	}
	if _, _, err := ac.allowFile(dir, id, int64(len(contents)), time.Minute); err == nil {
		t.Fatal("closed connection accepted grant")
	}
}

func TestControlFileProgressCountsOutOfOrderChunksOnce(t *testing.T) {
	dir := t.TempDir()
	id := "0123456789abcdef.bin"
	data := bytes.Repeat([]byte("x"), 2*proto.FileChunkSize+7)
	if err := os.WriteFile(filepath.Join(dir, id), data, 0o600); err != nil {
		t.Fatal(err)
	}
	ac := &agentConn{}
	var progress []int64
	grant, cleanup, err := ac.allowFile(dir, id, int64(len(data)), time.Minute, func(n int64) bool { progress = append(progress, n); return true })
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	read := func(offset int64) *proto.Message {
		payload, _ := json.Marshal(proto.FileChunkRequest{TransferID: grant, FileID: id, Offset: offset})
		return ac.fileResponse(&proto.Message{ID: "chunk", Payload: payload})
	}
	if !read(proto.FileChunkSize).OK || !read(0).OK || !read(proto.FileChunkSize).OK || !read(2*proto.FileChunkSize).OK {
		t.Fatal("out-of-order chunk read failed")
	}
	if len(progress) != 3 || progress[0] != proto.FileChunkSize || progress[1] != 2*proto.FileChunkSize || progress[2] != int64(len(data)) {
		t.Fatalf("progress counted duplicate or moved backwards: %v", progress)
	}
	if read(1).OK {
		t.Fatal("unaligned read accepted")
	}
}

func TestUpgradeFileResponsesGetLongerWriteDeadline(t *testing.T) {
	if controlWriteTimeout(&proto.Message{Type: proto.TypeFileResponse}) != 4*time.Minute {
		t.Fatal("file response deadline too short")
	}
	if controlWriteTimeout(&proto.Message{Type: proto.TypeResp}) != 10*time.Second {
		t.Fatal("ordinary response deadline changed")
	}
}

func TestLegacyForwardUploadRequiresUpgrade(t *testing.T) {
	a := &apiServer{cfg: &Config{}, hub: &Hub{nodes: map[string]*nodeEntry{"n": {conn: &agentConn{localHost: "127.0.0.1"}}}}}
	if _, err := a.callFile("n", proto.ActionPutFile, "app", proto.PutFilePayload{}, time.Second); err == nil {
		t.Fatal("legacy agent must get an upgrade error before any download")
	}
}

func TestFileGrantReportsLatestConcurrencyEpoch(t *testing.T) {
	dir := t.TempDir()
	id := "0123456789abcdef.bin"
	if err := os.WriteFile(filepath.Join(dir, id), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	conn := &agentConn{}
	grant, cleanup, err := conn.allowFile(dir, id, 4, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var workers []int
	conn.setFileWorkerReporter(grant, func(n int) { workers = append(workers, n) })
	read := func(count int, epoch uint64) {
		payload, _ := json.Marshal(proto.FileChunkRequest{TransferID: grant, FileID: id, Offset: 0, Concurrency: count, ConcurrencyEpoch: epoch})
		if result := conn.fileResponse(&proto.Message{Payload: payload}); !result.OK {
			t.Fatal(result.Error)
		}
	}
	read(5, 0)
	read(3, 1)
	read(5, 0)
	read(64, 2)
	if len(workers) != 3 || workers[0] != 5 || workers[1] != 3 || workers[2] != 64 {
		t.Fatalf("stale concurrency replaced current value: %v", workers)
	}
}

// wireAgent plays the Agent's side of one control connection: the test reads
// what the Server sends and answers by hand.
type wireAgent struct {
	t       *testing.T
	api     *apiServer
	tracker *OperationTracker
	conn    *agentConn
	replies chan *proto.Message // file chunks
	calls   chan *proto.Message // everything else
	in      chan *proto.Message
	ended   chan struct{}
	seq     int
}

func newWireAgent(t *testing.T, replyPaused bool) *wireAgent {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	w := &wireAgent{t: t, tracker: newOperationTracker(), replies: make(chan *proto.Message, 64), calls: make(chan *proto.Message, 16),
		in: make(chan *proto.Message), ended: make(chan struct{})}
	hub := NewHub("token", paths.NodesFile())
	w.conn = &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}, writeFn: func(m *proto.Message) error {
		sent := *m
		if m.Type == proto.TypeFileResponse {
			w.replies <- &sent
		} else {
			w.calls <- &sent
		}
		return nil
	}}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n", ControlFiles: true, TransferPause: replyPaused}, conn: w.conn}
	w.api = &apiServer{paths: paths, hub: hub, operations: w.tracker}
	go func() {
		defer close(w.ended)
		hub.dispatchLoop("n", w.conn, func() (*proto.Message, error) {
			if m, ok := <-w.in; ok {
				return m, nil
			}
			return nil, io.EOF
		})
	}()
	return w
}

// wireTransfer is one file the Server is distributing to a wireAgent.
type wireTransfer struct {
	agent              *wireAgent
	operation, fileID  string
	callID, transferID string
	data               []byte
	result             chan error
}

func (w *wireAgent) distribute(fileID string, data []byte, timeout time.Duration) *wireTransfer {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.api.paths.UploadsDir(), fileID), data, 0o600); err != nil {
		w.t.Fatal(err)
	}
	r, id := w.tracker.begin(httptest.NewRequest(http.MethodPost, "/api/nodes/n/services/app/file", nil), principal{Username: "admin", Role: "admin"}, "127.0.0.1")
	w.tracker.registerFile(r, fileID)
	x := &wireTransfer{agent: w, operation: id, fileID: fileID, data: data, result: make(chan error, 1)}
	go func() {
		_, err := w.api.callFile("n", proto.ActionPutFile, "app", proto.PutFilePayload{FileID: fileID, Size: int64(len(data))}, timeout)
		x.result <- err
	}()
	call := w.call()
	var payload proto.PutFilePayload
	if err := json.Unmarshal(call.Payload, &payload); err != nil || payload.TransferID == "" {
		w.t.Fatalf("no transfer grant: %s %v", call.Payload, err)
	}
	x.callID, x.transferID = call.ID, payload.TransferID
	return x
}

func (w *wireAgent) call() *proto.Message {
	w.t.Helper()
	select {
	case m := <-w.calls:
		return m
	case <-time.After(3 * time.Second):
		w.t.Fatal("the Server sent no request")
		return nil
	}
}

func (w *wireAgent) pause(x *wireTransfer, paused bool) {
	w.t.Helper()
	if err := w.tracker.setPaused(x.operation, paused); err != nil {
		w.t.Fatal(err)
	}
}

// ask requests one chunk and returns the request's ID.
func (x *wireTransfer) ask(index int) string {
	x.agent.seq++
	id := fmt.Sprintf("chunk-%d", x.agent.seq)
	payload, _ := json.Marshal(proto.FileChunkRequest{TransferID: x.transferID, FileID: x.fileID, Offset: int64(index) * proto.FileChunkSize, Concurrency: 2})
	x.agent.in <- &proto.Message{Type: proto.TypeFileRequest, ID: id, Payload: payload}
	return id
}

func (w *wireAgent) reply(id string) (*proto.Message, proto.FileChunk) {
	w.t.Helper()
	select {
	case m := <-w.replies:
		var chunk proto.FileChunk
		if m.ID != id || m.OK && json.Unmarshal(m.Data, &chunk) != nil {
			w.t.Fatalf("answer %q (%v) to request %q", m.ID, m.Error, id)
		}
		return m, chunk
	case <-time.After(3 * time.Second):
		w.t.Fatalf("no answer to %s", id)
		return nil, proto.FileChunk{}
	}
}

func (w *wireAgent) silent(wait time.Duration, why string) {
	w.t.Helper()
	select {
	case m := <-w.replies:
		w.t.Fatalf("%s: the Server answered %s with %d bytes %s", why, m.ID, len(m.Data), m.Error)
	case <-time.After(wait):
	}
}

func (x *wireTransfer) wantData(id string, index int) {
	x.agent.t.Helper()
	start := index * proto.FileChunkSize
	end := start + proto.FileChunkSize
	if end > len(x.data) {
		end = len(x.data)
	}
	if m, chunk := x.agent.reply(id); !m.OK || chunk.Paused || chunk.Offset != int64(start) || !bytes.Equal(chunk.Data, x.data[start:end]) {
		x.agent.t.Fatalf("chunk %d: ok=%v %s paused=%v %d bytes", index, m.OK, m.Error, chunk.Paused, len(chunk.Data))
	}
}

func (x *wireTransfer) finish() {
	x.agent.t.Helper()
	x.agent.in <- &proto.Message{Type: proto.TypeResp, ID: x.callID, OK: true}
	x.wantResult("")
}

func (x *wireTransfer) wantResult(want string) {
	x.agent.t.Helper()
	select {
	case err := <-x.result:
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			x.agent.t.Fatalf("distribution ended with %v, want %q", err, want)
		}
	case <-time.After(5 * time.Second):
		x.agent.t.Fatalf("distribution did not end, want %q", want)
	}
}

func (w *wireAgent) disconnect() {
	w.t.Helper()
	close(w.in)
	select {
	case <-w.ended:
	case <-time.After(3 * time.Second):
		w.t.Fatal("the connection's cleanup did not end")
	}
}

func fileOfChunks(chunks int) []byte {
	data := make([]byte, chunks*proto.FileChunkSize-100)
	for i := range data {
		data[i] = byte(i >> 12)
	}
	return data
}

// An Agent that knows about pauses is told at once, without data, however
// long it lasts: neither the grant nor the call runs out of time meanwhile.
func TestControlFilePauseAnswersWithoutDataAndStopsTheClock(t *testing.T) {
	w := newWireAgent(t, true)
	const timeout = 700 * time.Millisecond
	x := w.distribute("0123456789abcdef.bin", fileOfChunks(3), timeout)
	x.wantData(x.ask(0), 0)
	w.pause(x, true)
	// The send limit is used up for a long time: a paused reply takes nothing
	// from it and does not wait for it.
	limit := newRateLimiter()
	limit.setLimit(minTransferLimit)
	limit.reserve(50 << 20)
	w.api.hub.setFileSendLimit(limit)
	paused := time.Now()
	for time.Since(paused) < timeout+300*time.Millisecond {
		m, chunk := w.reply(x.ask(1))
		if !m.OK || !chunk.Paused || chunk.RetryAfterMS != 500 || len(chunk.Data) != 0 || chunk.EOF || chunk.TransferID != x.transferID || chunk.FileID != x.fileID || chunk.Offset != proto.FileChunkSize {
			t.Fatalf("paused reply: ok=%v %s %+v", m.OK, m.Error, chunk)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if state := operationState(t, w.tracker, x.operation); state.TransferBytes != proto.FileChunkSize || !state.Paused {
		t.Fatalf("progress moved while paused: %+v", state)
	}
	select {
	case err := <-x.result:
		t.Fatalf("the call ended while paused: %v", err)
	default:
	}
	limit.setLimit(0)
	w.pause(x, false)
	x.wantData(x.ask(1), 1)
	x.wantData(x.ask(2), 2)
	if state := operationState(t, w.tracker, x.operation); state.TransferBytes != int64(len(x.data)) || state.Pausable {
		t.Fatalf("after the last chunk: %+v", state)
	}
	x.finish()

	// Time that is not spent paused still runs out, at the same length as ever.
	started := time.Now()
	late := w.distribute("0123456789abcdee.bin", fileOfChunks(2), timeout)
	w.pause(late, true)
	time.Sleep(timeout)
	w.pause(late, false)
	late.wantResult("超时")
	if elapsed := time.Since(started); elapsed < 2*timeout || elapsed > 2*timeout+1500*time.Millisecond {
		t.Fatalf("a transfer paused for %v ended after %v", timeout, elapsed)
	}
	w.disconnect()
}

// The pauses of one machine's transfer give the next machine no extra time.
func TestControlFilePauseCountsForItsOwnMachineOnly(t *testing.T) {
	w := newWireAgent(t, true)
	x := w.distribute("0123456789abcdef.bin", fileOfChunks(1), time.Minute)
	w.pause(x, true)
	time.Sleep(600 * time.Millisecond)
	w.pause(x, false)
	x.wantData(x.ask(0), 0)
	x.finish()
	started := time.Now()
	go func() {
		_, err := w.api.callFile("n", proto.ActionPutFile, "app", proto.PutFilePayload{FileID: x.fileID, Size: int64(len(x.data))}, 200*time.Millisecond)
		x.result <- err
	}()
	w.call()
	x.wantResult("超时")
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("the second machine's call ran for %v", elapsed)
	}
	w.disconnect()
}

func TestControlFileEndedWhilePausedRefusesTheNextRequest(t *testing.T) {
	for _, replyPaused := range []bool{true, false} {
		w := newWireAgent(t, replyPaused)
		x := w.distribute("0123456789abcdef.bin", fileOfChunks(3), time.Minute)
		x.wantData(x.ask(0), 0)
		w.pause(x, true)
		held := x.ask(1)
		if replyPaused {
			if _, chunk := w.reply(held); !chunk.Paused {
				t.Fatalf("not told of the pause: %+v", chunk)
			}
		} else {
			w.silent(100*time.Millisecond, "paused")
		}
		if err := w.tracker.cancel(x.operation); err != nil {
			t.Fatal(err)
		}
		x.wantResult("终止")
		if replyPaused {
			held = x.ask(1)
		}
		if m, _ := w.reply(held); m.OK {
			t.Fatal("a chunk went out after the distribution was ended")
		}
		w.disconnect()
	}
}

// An older Agent would take a reply without data for a broken chunk: its
// requests wait at the Server, and nothing else on the connection does.
func TestControlFilePauseHoldsOlderAgentsRequests(t *testing.T) {
	w := newWireAgent(t, false)
	x := w.distribute("0123456789abcdef.bin", fileOfChunks(4), time.Minute)
	other := w.distribute("0123456789abcdee.bin", fileOfChunks(2), time.Minute)
	x.wantData(x.ask(0), 0)
	w.pause(x, true)
	first := x.ask(1)
	w.silent(150*time.Millisecond, "paused")
	// More requests than the Server queues per connection: none may stop it
	// from reading on.
	for i := 0; i < 80; i++ {
		x.ask(2)
	}
	other.wantData(other.ask(0), 0)
	pong := make(chan error, 1)
	go func() {
		_, err := w.api.hub.callConn(w.conn, proto.ActionPing, "", nil, 3*time.Second)
		pong <- err
	}()
	w.in <- &proto.Message{Type: proto.TypeResp, ID: w.call().ID, OK: true}
	if err := <-pong; err != nil {
		t.Fatalf("another call behind the paused transfer: %v", err)
	}
	w.silent(50*time.Millisecond, "paused")
	w.pause(x, false)
	answered := map[string]bool{}
	for i := 0; i < 81; i++ {
		select {
		case m := <-w.replies:
			if !m.OK || answered[m.ID] {
				t.Fatalf("answer %s after continuing: ok=%v %s", m.ID, m.OK, m.Error)
			}
			answered[m.ID] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("%d of 81 held requests answered after continuing", i)
		}
	}
	if !answered[first] {
		t.Fatal("the first held request was not answered")
	}
	x.wantData(x.ask(3), 3)
	x.finish()
	other.wantData(other.ask(1), 1)
	other.finish()
	w.disconnect()
}

// A request held for so long that the Agent has given up on it is dropped:
// the Agent asks again, and gets the chunk once.
func TestControlFilePauseDropsRequestsTheAgentGaveUpOn(t *testing.T) {
	defer func(stale time.Duration) { fileRequestStale = stale }(fileRequestStale)
	fileRequestStale = 200 * time.Millisecond
	w := newWireAgent(t, false)
	x := w.distribute("0123456789abcdef.bin", fileOfChunks(2), time.Minute)
	w.pause(x, true)
	x.ask(0)
	w.silent(250*time.Millisecond, "paused")
	again := x.ask(0)
	w.pause(x, false)
	x.wantData(again, 0)
	w.silent(100*time.Millisecond, "given up by the Agent")

	// The connection ends with a request still held: nothing is left waiting.
	w.pause(x, true)
	x.ask(1)
	w.silent(50*time.Millisecond, "paused")
	w.disconnect()
	if state := operationState(t, w.tracker, x.operation); !state.Paused {
		t.Fatalf("the pause ended with the connection: %+v", state)
	}
}
