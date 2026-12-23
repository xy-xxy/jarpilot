//go:build !windows

package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/text/encoding/simplifiedchinese"

	"jarpilot/internal/proto"
)

func init() {
	testPrograms["crest"] = fakeCrest
	testPrograms["nginx"] = fakeDaemonNginx
	testPrograms["old-agent"] = fakeOldAgent
}

// ownLogLines is how many lines the fake Crest puts in its own log before it
// rotates it.
const ownLogLines = 20

// fakeCrest stays in the foreground like Crest and prints a line to stdout
// and one to stderr every 20 ms. It does nothing about SIGPIPE, so a pipe
// nobody reads any more ends it. Words in its configuration file change what
// it does; it ends when that file is gone, so no test leaves one behind. With
// "own-log" it also writes log/console.log, as Crest 1.4.0 and later do, and
// renames it to console-rotated.log after ownLogLines lines.
func fakeCrest(args []string) int {
	op, conf := "", ""
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "-s":
			op = args[i+1]
		case "-c":
			conf = args[i+1]
		}
	}
	data, err := os.ReadFile(conf)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	has := func(word string) bool { return strings.Contains(string(data), word) }
	dir := filepath.Dir(conf)
	if op != "" {
		pid := readPID(filepath.Join(dir, "crest.pid"))
		if pid == 0 || !processAlive(pid) || has("no-status") {
			fmt.Println("control channel unreachable")
			return 1
		}
		if op == "stop" {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
		fmt.Printf("pid=%d listening=127.0.0.1:8080\n", pid)
		return 0
	}
	runs, err := os.OpenFile(filepath.Join(dir, "runs.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 1
	}
	fmt.Fprintln(runs, os.Getpid())
	runs.Close()
	if has("broken-gbk") {
		out, _ := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("启动失败：端口 80 被占用\n"))
		_, _ = os.Stderr.Write(out)
		return 1
	}
	if has("broken") {
		fmt.Fprintln(os.Stderr, "config error: unknown directive")
		return 1
	}
	if has("slow-stop") {
		term := make(chan os.Signal, 1)
		signal.Notify(term, syscall.SIGTERM)
		go func() { <-term; time.Sleep(400 * time.Millisecond); os.Exit(0) }()
	}
	if err := os.WriteFile(filepath.Join(dir, "crest.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return 1
	}
	var own *os.File
	ownPath := filepath.Join(dir, "log", "console.log")
	for i := 0; ; i++ {
		if has("own-log") {
			if i == ownLogLines {
				if own.Close() != nil || os.Rename(ownPath, filepath.Join(dir, "log", "console-rotated.log")) != nil {
					return 4
				}
				own = nil
			}
			if own == nil {
				if own, err = os.OpenFile(ownPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
					return 4
				}
			}
			if _, err := fmt.Fprintf(own, "own %d\n", i); err != nil {
				return 4
			}
		}
		if _, err := fmt.Fprintf(os.Stdout, "out %d\n", i); err != nil {
			return 3
		}
		if _, err := fmt.Fprintf(os.Stderr, "err %d\n", i); err != nil {
			return 3
		}
		if _, err := os.Stat(conf); err != nil {
			return 0
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// fakeDaemonNginx goes to the background like nginx on Linux and macOS: the
// launcher exits first, and the master writes logs/nginx.pid a little later.
func fakeDaemonNginx(args []string) int {
	if len(args) < 2 || args[0] != "-p" {
		return 0 // nginx -V
	}
	prefix := args[1]
	if os.Getenv("JARPILOT_FAKE_NGINX_MASTER") == "" {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), "JARPILOT_FAKE_NGINX_MASTER=1")
		applyDetachedSysProcAttr(cmd)
		if cmd.Start() != nil {
			return 1
		}
		return 0
	}
	if _, err := os.Stat(filepath.Join(prefix, "dies")); err == nil {
		return 1
	}
	time.Sleep(100 * time.Millisecond)
	if os.WriteFile(filepath.Join(prefix, "logs", "nginx.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644) != nil {
		return 1
	}
	for {
		if _, err := os.Stat(prefix); err != nil {
			return 0
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// fakeOldAgent is an Agent of its own process, to be ended while the proxy it
// started goes on. "start" starts the proxy and exits at once; "serve" runs
// as the installed Agent does until it is killed.
func fakeOldAgent(args []string) int {
	nginxStartSettle = 500 * time.Millisecond
	nginxWatchInterval = 100 * time.Millisecond
	paths := NewPaths(args[1])
	if args[0] == "serve" {
		if err := NewProgram(paths.Base).Start(nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		select {}
	}
	cfg, err := LoadAgentConfig(paths.AgentConfig())
	if err == nil {
		err = paths.EnsureDirs()
	}
	var c *Connector
	if err == nil {
		c, err = NewConnector(cfg, NewManager(cfg, paths), paths)
	}
	var out map[string]any
	if err == nil {
		out, err = c.NginxExec(proto.NginxExecPayload{Op: "start"})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
	return 0
}

func readPID(path string) int {
	data, _ := os.ReadFile(path)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

// linkTestProgram puts the test binary at dir/name, where it acts as that
// program.
func linkTestProgram(t *testing.T, dir, name string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.Symlink(self, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// killProxy ends the process and waits until it is gone.
func killProxy(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 {
		t.Fatal("no proxy process")
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	waitFor(t, func() bool { return !processAlive(pid) }, "the proxy to end")
}

// testCrest installs the fake Crest with this configuration, and ends what
// runs of it after the test.
func testCrest(t *testing.T, conf string) NginxConfig {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "crest")
	ng := NginxConfig{Type: "crest", Bin: linkTestProgram(t, dir, "crest"), ConfFile: filepath.Join(dir, "crest.yml")}
	writeTestFile(t, ng.ConfFile, conf)
	t.Cleanup(func() {
		if pid := readPID(filepath.Join(dir, "crest.pid")); pid > 0 && processAlive(pid) {
			killProxy(t, pid)
		}
	})
	return ng
}

func setNginxStartSettle(t *testing.T, settle time.Duration) {
	t.Helper()
	old := nginxStartSettle
	nginxStartSettle = settle
	t.Cleanup(func() { nginxStartSettle = old })
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return info.Size()
}

// An Agent upgrade ends the Agent that started the proxy. Crest prints as it
// works; when that went to a pipe the Agent read, the first line after the
// Agent ended killed it with SIGPIPE.
func TestProxyOutlivesTheAgentThatStartedIt(t *testing.T) {
	ng := testCrest(t, "")
	dir := filepath.Dir(ng.Bin)
	paths := NewPaths(t.TempDir())
	if err := SaveAgentConfig(paths.AgentConfig(), &AgentConfig{Nginx: &ng}); err != nil {
		t.Fatal(err)
	}
	agent := exec.Command(linkTestProgram(t, t.TempDir(), "old-agent"), "start", paths.Base)
	agent.Stderr = os.Stderr
	data, err := agent.Output()
	if err != nil {
		t.Fatalf("old Agent: %v %s", err, data)
	}
	var out struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal(data, &out); err != nil || !out.OK || !strings.Contains(out.Output, "已在后台启动（未开启异常退出自动拉起") {
		t.Fatalf("start: %s %v", data, err)
	}

	// The old Agent is gone; the proxy prints on, to stdout and stderr.
	pid := readPID(filepath.Join(dir, "crest.pid"))
	console := filepath.Join(dir, "log", "stdio.log")
	lines := func(prefix string) int {
		data, _ := os.ReadFile(console)
		return strings.Count("\n"+string(data), "\n"+prefix+" ")
	}
	for round := 0; round < 3; round++ {
		stdout, stderr := lines("out"), lines("err")
		waitFor(t, func() bool { return lines("out") > stdout+3 && lines("err") > stderr+3 }, "more output on both streams")
	}
	if !processAlive(pid) {
		t.Fatal("the proxy ended with the Agent that started it")
	}
	if sid, err := unix.Getsid(pid); err != nil || sid != pid {
		t.Fatalf("session of the proxy: %d %v, want its own (%d)", sid, err, pid)
	}

	// The next Agent lists, shows and clears the log the proxy writes to.
	cfg, err := LoadAgentConfig(paths.AgentConfig())
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.NginxGet(); err != nil || got["running"] != true || got["pid"] != pid {
		t.Fatalf("status: %+v %v", got, err)
	}
	list, err := c.NginxLogList()
	if err != nil {
		t.Fatal(err)
	}
	if files := list["files"].([]proto.FileInfo); len(files) != 1 || files[0].Name != "stdio.log" || files[0].Size == 0 {
		t.Fatalf("logs: %+v", list)
	}
	tail, err := c.NginxLogTail(proto.LogsPayload{File: "stdio.log", Lines: 10000})
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(tail["lines"].([]string), "\n"); !strings.Contains(text, "--- jarpilot: starting "+ng.Bin) || !strings.Contains(text, "\nout 0") || !strings.Contains(text, "\nerr 0") {
		t.Fatalf("log: %s", text)
	}
	before := fileSize(console)
	if err := c.ClearNginxLog(proto.LogsPayload{File: "stdio.log"}); err != nil {
		t.Fatal(err)
	}
	if after := fileSize(console); after >= before {
		t.Fatalf("log not cleared: %d bytes, %d before", after, before)
	}
	waitFor(t, func() bool { return lines("out") > 3 && lines("err") > 3 }, "output after clearing the log")
	// Appending: a hole at the start would mean it writes at its old offset.
	if data, err := os.ReadFile(console); err != nil || strings.ContainsRune(string(data), 0) {
		t.Fatalf("log after clearing: %q %v", data, err)
	}
	if !processAlive(pid) {
		t.Fatal("clearing the log ended the proxy")
	}
}

// Crest rotates its own log/console.log while it runs. The output the Agent
// connected goes to another file, so that neither holds or fills the other's.
func TestNginxCrestRotatesItsOwnLogBesideItsOutput(t *testing.T) {
	setNginxStartSettle(t, 100*time.Millisecond)
	c := testConnector(t, nil)
	ng := testCrest(t, "own-log")
	c.cfg.Nginx = &ng
	dir := filepath.Dir(ng.Bin)
	if out, err := c.NginxExec(proto.NginxExecPayload{Op: "start"}); err != nil || out["ok"] != true {
		t.Fatalf("start: %+v %v", out, err)
	}
	stdio := filepath.Join(dir, "log", "stdio.log")
	own, rotated := filepath.Join(dir, "log", "console.log"), filepath.Join(dir, "log", "console-rotated.log")
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	waitFor(t, func() bool { return fileSize(rotated) > 0 && fileSize(own) > 0 }, "Crest to rotate its log")
	pid := readPID(filepath.Join(dir, "crest.pid"))

	// Both go on after the rename, and each line is in one file only.
	size, ownSize := fileSize(stdio), fileSize(own)
	waitFor(t, func() bool { return fileSize(stdio) > size+100 && fileSize(own) > ownSize+50 }, "more output after the rename")
	want := ""
	for i := 0; i < ownLogLines; i++ {
		want += fmt.Sprintf("own %d\n", i)
	}
	if got := read(rotated); got != want {
		t.Fatalf("rotated log: %q", got)
	}
	if got := read(own); !strings.HasPrefix(got, fmt.Sprintf("own %d\n", ownLogLines)) || strings.Contains(got, "out ") || strings.Contains(got, "err ") || strings.Contains(got, "jarpilot") {
		t.Fatalf("Crest's own log: %q", got)
	}
	last := fmt.Sprintf(" %d\n", ownLogLines)
	if got := read(stdio); !strings.Contains(got, "--- jarpilot: starting "+ng.Bin) || strings.Contains(got, "own ") ||
		strings.Count(got, "\nout 0\n") != 1 || strings.Count(got, "\nerr 0\n") != 1 || !strings.Contains(got, "\nout"+last) || !strings.Contains(got, "\nerr"+last) {
		t.Fatalf("output: %q", got)
	}

	// The page lists all three, and clears the output in place.
	list, err := c.NginxLogList()
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, file := range list["files"].([]proto.FileInfo) {
		names = append(names, file.Name)
	}
	if got := strings.Join(names, " "); got != "console-rotated.log console.log stdio.log" {
		t.Fatalf("logs: %s", got)
	}
	ownSize = fileSize(own)
	if err := c.ClearNginxLog(proto.LogsPayload{File: "stdio.log"}); err != nil {
		t.Fatal(err)
	}
	if got := read(stdio); strings.Contains(got, "jarpilot") || strings.Contains(got, "\nout 0\n") {
		t.Fatalf("output not cleared: %q", got)
	}
	waitFor(t, func() bool { return strings.Count(read(stdio), "out ") > 3 && strings.Count(read(stdio), "err ") > 3 }, "output after clearing it")
	// Appending: a hole at the start would mean it writes at its old offset.
	if strings.ContainsRune(read(stdio), 0) {
		t.Fatalf("output after clearing: %q", read(stdio))
	}
	if fileSize(own) < ownSize || read(rotated) != want {
		t.Fatal("clearing the output changed Crest's own logs")
	}
	if !processAlive(pid) || proxyRuns(dir) != 1 {
		t.Fatalf("Crest did not keep running: %d runs", proxyRuns(dir))
	}
}

// What a start that failed at once printed is shown decoded, and only that.
func TestNginxStartShowsWhyTheProgramStopped(t *testing.T) {
	setNginxStartSettle(t, 20*time.Second)
	c := testConnector(t, nil)
	ng := testCrest(t, "broken-gbk")
	c.cfg.Nginx = &ng
	for round := 0; round < 2; round++ { // the second start follows the first one's output
		out, err := c.NginxExec(proto.NginxExecPayload{Op: "start"})
		if err != nil {
			t.Fatal(err)
		}
		if out["ok"] != false || out["output"] != "启动失败：端口 80 被占用" || out["error"] != "exit status 1" || out["command"] != ng.Bin+" -c "+ng.ConfFile {
			t.Fatalf("failed start: %+v", out)
		}
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(ng.Bin), "log", "stdio.log"))
	if err != nil || strings.Count(string(data), "\n--- jarpilot: starting "+ng.Bin+" -c "+ng.ConfFile+" at ") != 2 {
		t.Fatalf("stdio.log: %q %v", data, err)
	}
}

func TestNginxConsoleOutputIsLimitedToWholeCharacters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.log")
	gbk, err := simplifiedchinese.GB18030.NewEncoder().String("端口被占用")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ content, want string }{
		"nothing":        {"", ""},
		"UTF-8":          {" 端口被占用\n", "端口被占用"},
		"GBK":            {gbk + "\r\n", "端口被占用"},
		"cut in UTF-8":   {strings.Repeat("a", nginxConsoleLimit-1) + "端口", strings.Repeat("a", nginxConsoleLimit-1)},
		"cut after text": {strings.Repeat("a", nginxConsoleLimit) + "端口", strings.Repeat("a", nginxConsoleLimit)},
	} {
		writeTestFile(t, path, "before\n"+tc.content)
		if got := nginxConsoleOutput(path, int64(len("before\n"))); got != tc.want {
			t.Errorf("%s: %d bytes %.40q, want %d bytes", name, len(got), got, len(tc.want))
		}
	}
	if got := nginxConsoleOutput(filepath.Join(t.TempDir(), "missing"), 0); got != "" {
		t.Errorf("missing file: %q", got)
	}
}

// A system nginx has no prefix; its program's directory (/usr/sbin) is not
// the place for logs.
func TestNginxWithoutPrefixLogsToTheAgentDirectory(t *testing.T) {
	setNginxStartSettle(t, 20*time.Second)
	c := testConnector(t, nil)
	sbin, etc := t.TempDir(), t.TempDir()
	bin := filepath.Join(sbin, "nginx")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'bind() failed' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(etc, "nginx.conf"), "events {}\n")
	c.cfg.Nginx = &NginxConfig{Type: "nginx", Bin: bin, ConfFile: filepath.Join(etc, "nginx.conf")}
	if prefix := c.cfg.Nginx.Resolved().Prefix; prefix != "" {
		t.Fatalf("prefix %q", prefix)
	}
	out, err := c.NginxExec(proto.NginxExecPayload{Op: "start"})
	if err != nil || out["ok"] != false || out["output"] != "bind() failed" {
		t.Fatalf("start: %+v %v", out, err)
	}
	if entries, err := os.ReadDir(sbin); err != nil || len(entries) != 1 {
		t.Fatalf("created beside the program: %v %v", entries, err)
	}
	if data, err := os.ReadFile(filepath.Join(c.paths.LogsDir(), "nginx-console.log")); err != nil || !strings.Contains(string(data), "bind() failed") {
		t.Fatalf("Agent directory: %q %v", data, err)
	}
}

func TestNginxConsoleLogPlaceAndRotation(t *testing.T) {
	c := testConnector(t, nil)
	prefix := t.TempDir()
	open := func(ng NginxConfig) string {
		t.Helper()
		f, err := c.openNginxConsole(ng)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		return f.Name()
	}
	crestDir := t.TempDir()
	fallback := filepath.Join(c.paths.LogsDir(), "nginx-console.log")
	for console, ng := range map[string]NginxConfig{
		filepath.Join(prefix, "logs", "console.log"): {Type: "nginx", Bin: "/usr/sbin/nginx", Prefix: prefix},
		filepath.Join(crestDir, "log", "stdio.log"):  {Type: "crest", Bin: filepath.Join(crestDir, "crest")},
	} {
		if got := open(ng); got != console {
			t.Fatalf("%s with a directory: %s, want %s", ng.Type, got, console)
		}
		// Larger than service logs may grow: kept once as .1.
		writeTestFile(t, console+".1", "older")
		if err := os.Truncate(console, maxLogSize+1); err != nil {
			t.Fatal(err)
		}
		open(ng)
		if fileSize(console) != 0 || fileSize(console+".1") != maxLogSize+1 {
			t.Fatalf("%s rotation: %d and %d bytes", ng.Type, fileSize(console), fileSize(console+".1"))
		}
	}
	// Crest's own log is not the Agent's to create or rotate.
	if _, err := os.Stat(filepath.Join(crestDir, "log", "console.log")); !os.IsNotExist(err) {
		t.Fatalf("Crest's console.log: %v", err)
	}
	// No place for the log there: the Agent's own directory.
	blocked := t.TempDir()
	writeTestFile(t, filepath.Join(blocked, "logs"), "a file")
	writeTestFile(t, filepath.Join(blocked, "log"), "a file")
	missing := filepath.Join(t.TempDir(), "mistyped")
	for _, ng := range []NginxConfig{
		{Type: "nginx", Bin: "nginx", Prefix: blocked},
		{Type: "nginx", Bin: "nginx", Prefix: missing},
		{Type: "nginx", Bin: "nginx"},
		{Type: "crest", Bin: "crest"},
		{Type: "crest", Bin: filepath.Join(blocked, "crest")},
	} {
		if got := open(ng); got != fallback {
			t.Errorf("%+v: %s", ng, got)
		}
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("a prefix that does not exist was created: %v", err)
	}
}

// Whoever may write to the proxy's directory must not get an Agent that runs
// as root to write to another file.
func TestNginxStartRefusesALinkedConsoleLog(t *testing.T) {
	setNginxStartSettle(t, 300*time.Millisecond)
	c := testConnector(t, nil)
	ng := testCrest(t, "")
	c.cfg.Nginx = &ng
	dir := filepath.Dir(ng.Bin)
	console := filepath.Join(dir, "log", "stdio.log")
	if err := os.Mkdir(filepath.Dir(console), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "passwd")
	writeTestFile(t, outside, "root\n")
	beside := filepath.Join(dir, "log", "access.log")
	writeTestFile(t, beside, "")
	refused := func(what string) {
		t.Helper()
		out, err := c.NginxExec(proto.NginxExecPayload{Op: "start"})
		if err == nil || !strings.Contains(err.Error(), console) || !strings.Contains(err.Error(), "符号链接") {
			t.Fatalf("%s: %+v %v", what, out, err)
		}
	}
	for what, target := range map[string]string{"link out": outside, "link inside": beside, "dangling link": filepath.Join(t.TempDir(), "new")} {
		if err := os.Symlink(target, console); err != nil {
			t.Fatal(err)
		}
		refused(what)
		if what == "dangling link" {
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("created through the link: %v", err)
			}
		}
		if err := os.Remove(console); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(console, 0o644); err != nil {
		t.Fatal(err)
	}
	refused("named pipe")
	if data, _ := os.ReadFile(outside); string(data) != "root\n" || fileSize(beside) != 0 {
		t.Fatalf("written through a link: %q", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "runs.txt")); !os.IsNotExist(err) {
		t.Fatalf("the proxy was started all the same: %v", err)
	}
	// The same in the Agent's own directory.
	if err := os.Symlink(outside, filepath.Join(c.paths.LogsDir(), "nginx-console.log")); err != nil {
		t.Fatal(err)
	}
	if f, err := c.openNginxConsole(NginxConfig{Type: "nginx", Bin: "nginx"}); err == nil {
		f.Close()
		t.Fatal("a link in the Agent's logs directory was followed")
	}
}
