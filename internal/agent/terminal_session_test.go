package agent

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"jarpilot/internal/proto"
)

func readTerminalToEnd(t *testing.T, m *terminalManager, id string) (string, proto.TerminalReadResult) {
	t.Helper()
	var out strings.Builder
	offset := int64(0)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		result, err := m.read(proto.TerminalReadPayload{ID: id, Offset: offset, WaitMS: 2000})
		if err != nil {
			t.Fatal(err)
		}
		out.WriteString(result.Output)
		offset = result.Offset
		if result.Done {
			return out.String(), result
		}
	}
	t.Fatal("command did not end")
	return "", proto.TerminalReadResult{}
}

func skipTerminalShellTest(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell fixture")
	}
}

// The point of the feature: output arrives while the command still runs.
func TestTerminalSessionDeliversOutputWhileRunning(t *testing.T) {
	skipTerminalShellTest(t)
	m := &terminalManager{}
	t.Cleanup(m.stopAll)
	started, err := m.start(t.TempDir(), proto.TerminalExecPayload{Command: "echo first; sleep 30; echo second", TimeoutSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	result, err := m.read(proto.TerminalReadPayload{ID: started.ID, WaitMS: 10000})
	if err != nil || result.Output != "first\n" || result.Done || result.Offset != 6 {
		t.Fatalf("first read: %+v, %v", result, err)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Fatalf("output was held back for %s", took)
	}
	// Reading the same offset again returns the same output: a lost reply is harmless.
	if again, err := m.read(proto.TerminalReadPayload{ID: started.ID, WaitMS: 1000}); err != nil || again.Output != "first\n" {
		t.Fatalf("repeated read: %+v, %v", again, err)
	}
	begin = time.Now()
	if idle, err := m.read(proto.TerminalReadPayload{ID: started.ID, Offset: result.Offset, WaitMS: 200}); err != nil || idle.Output != "" || idle.Done || time.Since(begin) < 150*time.Millisecond {
		t.Fatalf("idle read: %+v, %v", idle, err)
	}
	if err := m.stop(started.ID); err != nil {
		t.Fatal(err)
	}
	if output, end := readTerminalToEnd(t, m, started.ID); !end.Stopped || end.TimedOut || strings.Contains(output, "second") {
		t.Fatalf("stopped command: %q %+v", output, end)
	}
	if err := m.stop(started.ID); err != nil {
		t.Fatalf("stopping an ended command: %v", err)
	}
}

func TestTerminalSessionReportsExitAndTimeout(t *testing.T) {
	skipTerminalShellTest(t)
	m := &terminalManager{}
	t.Cleanup(m.stopAll)
	run := func(command string, timeout int) (string, proto.TerminalReadResult) {
		t.Helper()
		started, err := m.start(t.TempDir(), proto.TerminalExecPayload{Command: command, TimeoutSeconds: timeout})
		if err != nil {
			t.Fatal(err)
		}
		return readTerminalToEnd(t, m, started.ID)
	}
	if output, end := run("echo out; echo err >&2; exit 7", 20); end.ExitCode != 7 || end.TimedOut || end.Stopped || output != "out\nerr\n" {
		t.Fatalf("exit: %q %+v", output, end)
	}
	if output, end := run("echo begin; sleep 30", 1); !end.TimedOut || end.ExitCode != -1 || output != "begin\n" {
		t.Fatalf("timeout: %q %+v", output, end)
	}
	// A background process keeps the pipe open; the command itself succeeded.
	if output, end := run("sleep 20 & echo started", 20); end.ExitCode != 0 || end.TimedOut || output != "started\n" {
		t.Fatalf("background process: %q %+v", output, end)
	}
	if output, end := run("echo 中文输出", 20); output != "中文输出\n" || end.ExitCode != 0 {
		t.Fatalf("chinese: %q %+v", output, end)
	}
}

// Ctrl+C reaches the program, so that ping can still print its summary; one that
// ignores it is killed.
func TestTerminalSessionStopInterruptsThenKills(t *testing.T) {
	skipTerminalShellTest(t)
	m := &terminalManager{}
	t.Cleanup(m.stopAll)
	started, err := m.start(t.TempDir(), proto.TerminalExecPayload{Command: `trap 'echo summary; exit 3' INT; echo ready; while :; do sleep 1; done`, TimeoutSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := m.read(proto.TerminalReadPayload{ID: started.ID, WaitMS: 10000}); err != nil || first.Output != "ready\n" {
		t.Fatalf("%+v, %v", first, err)
	}
	_ = m.stop(started.ID)
	if output, end := readTerminalToEnd(t, m, started.ID); output != "ready\nsummary\n" || end.ExitCode != 3 || !end.Stopped {
		t.Fatalf("interrupted: %q %+v", output, end)
	}

	started, err = m.start(t.TempDir(), proto.TerminalExecPayload{Command: `trap '' INT; echo ready; while :; do sleep 1; done`, TimeoutSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := m.read(proto.TerminalReadPayload{ID: started.ID, WaitMS: 10000}); err != nil || first.Output != "ready\n" {
		t.Fatalf("%+v, %v", first, err)
	}
	begin := time.Now()
	_ = m.stop(started.ID)
	if _, end := readTerminalToEnd(t, m, started.ID); !end.Stopped || time.Since(begin) > 10*time.Second {
		t.Fatalf("ignored interrupt: %+v after %s", end, time.Since(begin))
	}
}

func TestTerminalSessionBoundsMemory(t *testing.T) {
	s := &terminalSession{started: time.Now(), changed: make(chan struct{})}
	line := strings.Repeat("x", 99) + "\n"
	for i := 0; i < 30000; i++ {
		_, _ = s.Write([]byte(line))
	}
	if len(s.buf) > terminalSessionBuffer+terminalSessionSlack {
		t.Fatalf("buffer grew to %d", len(s.buf))
	}
	if total := s.start + int64(len(s.buf)); total != 30000*100 {
		t.Fatalf("offsets lost count: %d", total)
	}
	result := s.takeLocked(0)
	if !result.Skipped || len(result.Output) != terminalReadMax || !strings.HasPrefix(result.Output, "xxx") || result.Offset != s.start+terminalReadMax {
		t.Fatalf("dropped output: skipped=%v len=%d offset=%d start=%d", result.Skipped, len(result.Output), result.Offset, s.start)
	}
	// A huge line without a break must not stop the trimming.
	_, _ = s.Write([]byte(strings.Repeat("y", 3<<20)))
	if len(s.buf) > terminalSessionBuffer+terminalSessionSlack {
		t.Fatalf("buffer grew to %d", len(s.buf))
	}
}

func TestTerminalSessionsAreLimitedAndForgotten(t *testing.T) {
	skipTerminalShellTest(t)
	m := &terminalManager{}
	t.Cleanup(m.stopAll)
	for i := 0; i < terminalSessionMax; i++ {
		if _, err := m.start(t.TempDir(), proto.TerminalExecPayload{Command: "sleep 60", TimeoutSeconds: 120}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.start(t.TempDir(), proto.TerminalExecPayload{Command: "sleep 60", TimeoutSeconds: 120}); err == nil {
		t.Fatal("unlimited commands accepted")
	}
	m.stopAll()
	if _, err := m.start(t.TempDir(), proto.TerminalExecPayload{Command: "echo x"}); err == nil {
		t.Fatal("command accepted while the Agent stops")
	}

	m = &terminalManager{sessions: map[string]*terminalSession{}}
	for i := 0; i < terminalFinishedMax+10; i++ {
		m.sessions[string(rune('a'+i))] = &terminalSession{done: true, finished: time.Now().Add(-time.Duration(i) * time.Second)}
	}
	m.sessions["old"] = &terminalSession{done: true, finished: time.Now().Add(-terminalKeepFinished - time.Minute)}
	if running := m.pruneLocked(); running != 0 || len(m.sessions) != terminalFinishedMax || m.sessions["a"] == nil || m.sessions["old"] != nil {
		t.Fatalf("running=%d kept=%d", running, len(m.sessions))
	}
}

func TestTerminalSessionRejectsBadInput(t *testing.T) {
	m := &terminalManager{}
	for _, p := range []proto.TerminalExecPayload{{Command: " "}, {Command: "echo x", TimeoutSeconds: 3601}, {Command: "echo x", TimeoutSeconds: -1}, {Command: strings.Repeat("x", 4097)}, {Command: "a\x00b"}} {
		if _, err := m.start(t.TempDir(), p); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	if result, err := m.read(proto.TerminalReadPayload{ID: "missing", Offset: 5}); err != nil || !result.Done || !result.Lost || result.Offset != 5 {
		t.Errorf("unknown command: %+v, %v", result, err)
	}
	if err := m.stop("missing"); err == nil {
		t.Error("stopped an unknown command")
	}
	m.sessions = map[string]*terminalSession{"s": {changed: make(chan struct{})}}
	if _, err := m.read(proto.TerminalReadPayload{ID: "s", Offset: -1}); err == nil {
		t.Error("accepted a negative offset")
	}
}

// Characters that arrive in two pieces are not cut apart.
func TestTerminalSessionKeepsCharactersWhole(t *testing.T) {
	text := "来自 10.0.0.1 的回复: 字节=32 时间<1ms\n"
	check := func(raw []byte, split int, mayBeGBK bool) {
		t.Helper()
		s := &terminalSession{mayBeGBK: mayBeGBK, started: time.Now(), changed: make(chan struct{})}
		out, offset := "", int64(0)
		for _, piece := range [][]byte{raw[:split], raw[split:]} {
			_, _ = s.Write(piece)
			result := s.takeLocked(offset)
			out, offset = out+result.Output, result.Offset
		}
		s.done = true
		result := s.takeLocked(offset)
		if out += result.Output; out != text {
			t.Fatalf("split at %d: %q", split, out)
		}
	}
	for split := 0; split <= len(text); split++ {
		check([]byte(text), split, false)
		check([]byte(text), split, true)
	}
	raw, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	for split := 0; split <= len(raw); split++ {
		check(raw, split, true)
	}
	for _, test := range []struct {
		data string
		want int
	}{{"", 0}, {"abc", 0}, {"a\xc4", 1}, {"\xc4\xe3", 0}, {"\xc4\xe3\xba", 1}, {"\xc4\xe3a", 0}} {
		if got := incompleteGBK([]byte(test.data)); got != test.want {
			t.Errorf("incompleteGBK(%q) = %d", test.data, got)
		}
	}
	for _, test := range []struct {
		data string
		want int
	}{{"", 0}, {"abc", 0}, {"中", 0}, {"中"[:1], 1}, {"中"[:2], 2}, {"a\x80\x80\x80\x80", 0}} {
		if got := incompleteUTF8([]byte(test.data)); got != test.want {
			t.Errorf("incompleteUTF8(%q) = %d", test.data, got)
		}
	}
}
