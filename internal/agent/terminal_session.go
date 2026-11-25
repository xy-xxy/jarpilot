package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"jarpilot/internal/proto"
)

// A terminal session runs one command and keeps its latest output, which the
// Server reads piece by piece while the command is still running. Reading by
// offset makes a lost reply or a reconnect harmless.

const (
	terminalSessionMax    = 16
	terminalSessionBuffer = 1 << 20
	terminalSessionSlack  = 256 << 10 // so that not every write has to move the buffer
	terminalReadMax       = 64 << 10
	terminalReadWaitMax   = 20 * time.Second
	terminalCoalesce      = 60 * time.Millisecond // one reply for a burst of lines
	terminalKeepFinished  = 5 * time.Minute
	terminalFinishedMax   = 16
	terminalInterruptWait = 2 * time.Second
)

type terminalManager struct {
	mu       sync.Mutex
	sessions map[string]*terminalSession
	closed   bool
}

type terminalSession struct {
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	started time.Time
	exited  chan struct{}

	mu       sync.Mutex
	buf      []byte
	start    int64 // offset of buf[0]
	mayBeGBK bool
	gbk      bool // the output turned out not to be UTF-8
	changed  chan struct{}
	done     bool
	result   proto.TerminalReadResult // once done
	stopped  bool
	finished time.Time
}

func (s *terminalSession) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *terminalSession) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	if over := len(s.buf) - terminalSessionBuffer; over > terminalSessionSlack {
		// Drop whole lines, so that the rest does not begin inside a character.
		if line := bytes.IndexByte(s.buf[over:], '\n'); line >= 0 && line < terminalReadMax {
			over += line + 1
		}
		s.buf = append([]byte(nil), s.buf[over:]...)
		s.start += int64(over)
	}
	s.notifyLocked()
	return len(p), nil
}

func (m *terminalManager) start(dir string, input proto.TerminalExecPayload) (proto.TerminalStartResult, error) {
	p, err := proto.NormalizeTerminalStart(input)
	if err != nil {
		return proto.TerminalStartResult{}, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return proto.TerminalStartResult{}, err
	}
	id := hex.EncodeToString(raw[:])
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(p.TimeoutSeconds)*time.Second)
	s := &terminalSession{cancel: cancel, started: time.Now(), mayBeGBK: terminalMayBeGBK, exited: make(chan struct{}), changed: make(chan struct{})}
	s.cmd = terminalSessionCommand(ctx, p.Command)
	s.cmd.Dir = dir
	s.cmd.Cancel = func() error { return terminateTerminalCommand(s.cmd) }
	s.cmd.WaitDelay = 3 * time.Second
	s.cmd.Stdout, s.cmd.Stderr = s, s

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		cancel()
		return proto.TerminalStartResult{}, fmt.Errorf("Agent 正在停止")
	}
	running := m.pruneLocked()
	if running >= terminalSessionMax {
		cancel()
		return proto.TerminalStartResult{}, fmt.Errorf("该机器已有 %d 条终端命令在运行，请先停止不需要的命令", running)
	}
	if err := s.cmd.Start(); err != nil {
		cancel()
		return proto.TerminalStartResult{}, fmt.Errorf("启动终端命令失败: %w", err)
	}
	if m.sessions == nil {
		m.sessions = map[string]*terminalSession{}
	}
	m.sessions[id] = s
	go func() {
		s.wait(ctx)
		time.AfterFunc(terminalKeepFinished+time.Second, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.pruneLocked()
		})
	}()
	return proto.TerminalStartResult{ID: id}, nil
}

// pruneLocked forgets commands that ended a while ago, and the oldest of them
// when there are many, and returns how many are still running.
func (m *terminalManager) pruneLocked() int {
	running := 0
	ended := map[string]time.Time{}
	for id, s := range m.sessions {
		s.mu.Lock()
		if !s.done {
			running++
		} else if time.Since(s.finished) > terminalKeepFinished {
			delete(m.sessions, id)
		} else {
			ended[id] = s.finished
		}
		s.mu.Unlock()
	}
	for len(ended) > terminalFinishedMax {
		oldest := ""
		for id, at := range ended {
			if oldest == "" || at.Before(ended[oldest]) {
				oldest = id
			}
		}
		delete(ended, oldest)
		delete(m.sessions, oldest)
	}
	return running
}

func (s *terminalSession) wait(ctx context.Context) {
	err := s.cmd.Wait()
	timedOut := ctx.Err() == context.DeadlineExceeded
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.result = proto.TerminalReadResult{Done: true, ExitCode: terminalExitCode(s.cmd, err), TimedOut: timedOut, Stopped: s.stopped && !timedOut, DurationMS: time.Since(s.started).Milliseconds()}
	if timedOut {
		s.result.ExitCode = -1
	}
	s.done, s.finished = true, time.Now()
	close(s.exited)
	s.notifyLocked()
}

// terminalExitCode also covers a command that left a background process behind:
// Wait then reports that it stopped waiting for the output, not a failure.
func terminalExitCode(cmd *exec.Cmd, err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	return -1
}

func (m *terminalManager) get(id string) (*terminalSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil {
		return s, nil
	}
	return nil, fmt.Errorf("终端命令已结束或不存在")
}

// read returns output from offset on, waiting for some if there is none yet.
func (m *terminalManager) read(p proto.TerminalReadPayload) (proto.TerminalReadResult, error) {
	if p.Offset < 0 {
		return proto.TerminalReadResult{}, fmt.Errorf("输出位置无效")
	}
	s, err := m.get(p.ID)
	if err != nil { // not a failure to retry
		return proto.TerminalReadResult{Offset: p.Offset, Done: true, Lost: true, ExitCode: -1}, nil
	}
	wait := time.Duration(p.WaitMS) * time.Millisecond
	if wait < 0 || wait > terminalReadWaitMax {
		wait = terminalReadWaitMax
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	settled := false
	for expired := false; ; {
		s.mu.Lock()
		result := s.takeLocked(p.Offset)
		changed, pending := s.changed, result.Output != ""
		s.mu.Unlock()
		if result.Done || expired || pending && settled {
			return result, nil
		}
		if pending { // let a burst of lines arrive, then answer
			settled = true
			time.Sleep(terminalCoalesce)
			continue
		}
		select {
		case <-changed:
		case <-deadline.C:
			expired = true
		}
	}
}

func (s *terminalSession) takeLocked(offset int64) proto.TerminalReadResult {
	result := proto.TerminalReadResult{DurationMS: time.Since(s.started).Milliseconds()}
	end := s.start + int64(len(s.buf))
	if offset > end {
		offset = end
	}
	if offset < s.start {
		offset, result.Skipped = s.start, true
	}
	data := s.buf[offset-s.start:]
	last := true
	if len(data) > terminalReadMax {
		data, last = data[:terminalReadMax], false
	}
	text, used := s.decodeLocked(data, last && s.done)
	result.Output, result.Offset = text, offset+int64(used)
	if s.done && last {
		skipped := result.Skipped
		output, next := result.Output, result.Offset
		result = s.result
		result.Output, result.Offset, result.Skipped = output, next, skipped
	}
	return result
}

// decodeLocked decodes complete characters only, unless nothing will follow.
func (s *terminalSession) decodeLocked(data []byte, final bool) (string, int) {
	used := len(data)
	if !final {
		used -= incompleteUTF8(data)
	}
	if !s.mayBeGBK {
		return strings.ToValidUTF8(string(data[:used]), "�"), used
	}
	if !s.gbk && utf8.Valid(data[:used]) {
		return string(data[:used]), used
	}
	s.gbk = true
	used = len(data)
	if !final {
		used -= incompleteGBK(data)
	}
	return decodeConsoleText(data[:used]), used
}

func incompleteUTF8(data []byte) int {
	for n := 1; n < utf8.UTFMax && n <= len(data); n++ {
		if b := data[len(data)-n]; utf8.RuneStart(b) {
			if utf8.FullRune(data[len(data)-n:]) {
				return 0
			}
			return n
		}
	}
	return 0
}

// incompleteGBK is 1 if data ends with the first byte of a character.
func incompleteGBK(data []byte) int {
	i := 0
	for i < len(data) {
		if data[i] < 0x80 || data[i] == 0xff {
			i++
		} else {
			i += 2
		}
	}
	return i - len(data)
}

// stop interrupts the command like Ctrl+C, so that ping still prints its
// summary, and kills it if that does not end it.
func (m *terminalManager) stop(id string) error {
	s, err := m.get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.done {
		s.mu.Unlock()
		return nil
	}
	again := s.stopped
	s.stopped = true
	s.mu.Unlock()
	if again || interruptTerminalCommand(s.cmd) != nil {
		s.cancel()
		return nil
	}
	go func() {
		select {
		case <-s.exited:
		case <-time.After(terminalInterruptWait):
			s.cancel()
		}
	}()
	return nil
}

// stopAll ends every command when the Agent stops; they are its children and
// nobody could read or stop them afterwards.
func (m *terminalManager) stopAll() {
	m.mu.Lock()
	m.closed = true
	sessions := make([]*terminalSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.cancel()
	}
	timeout := time.After(2 * time.Second)
	for _, s := range sessions {
		select {
		case <-s.exited:
		case <-timeout:
			return
		}
	}
}
