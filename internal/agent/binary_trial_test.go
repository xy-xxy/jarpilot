//go:build !windows

package agent

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func installScript(t *testing.T, p proto.BinaryServiceInstallPayload, script string, mode os.FileMode) (*Connector, string, error) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeMachineEnv(paths, map[string]string{"JP_TRIAL_VALUE": "from-machine"}); err != nil {
		t.Fatal(err)
	}
	upload := []byte(script)
	if p.Kind == "cdm" {
		setInstallTarget(t, "linux", "amd64")
		upload = cdmRPM(t, script)
	}
	p.Name, p.Bind, p.Port, p.ConsolePort, p.Size, p.TransferID = "service", "127.0.0.1", 6380, 9001, int64(len(upload)), "test"
	p.DataDir = filepath.Join(t.TempDir(), "data")
	_, err = c.BinaryServiceInstall(p, func(_, dst, _ string, _ int64, _ string) error { return os.WriteFile(dst, upload, mode) })
	return c, p.DataDir, err
}

func TestTrialRunRejectsProgramsThatCannotRun(t *testing.T) {
	const linker = `echo "$0: error while loading shared libraries: libssl.so.1.1: cannot open shared object file: No such file or directory" >&2; exit 127`
	for name, tc := range map[string]struct {
		kind, script string
		want         []string
	}{
		"page size":            {"redis", "echo '<jemalloc>: Unsupported system page size' >&2\necho '<jemalloc>: Unsupported system page size' >&2\nkill -ABRT $$", []string{fmt.Sprintf("%d KB", os.Getpagesize()/1024), "内存页", "试运行输出：<jemalloc>: Unsupported system page size"}},
		"page size exit 0":     {"redis", "echo '<jemalloc>: Unsupported system page size'", []string{"内存页"}},
		"missing library":      {"redis", linker, []string{"缺少动态库 libssl.so.1.1，", "redis: error while loading"}},
		"missing library musl": {"rustfs", "echo 'Error loading shared library libz.so.1: No such file or directory (needed by x)'; exit 127", []string{"缺少动态库 libz.so.1，"}},
		"old glibc":            {"redis", "echo \"$0: /lib64/libc.so.6: version \\`GLIBC_2.34' not found (required by $0)\" >&2; exit 1", []string{"缺少 GLIBC_2.34，"}},
		"old cpu":              {"minio", "echo 'Fatal glibc error: CPU does not support x86-64-v2'; exit 127", []string{"CPU 不支持"}},
		"illegal instruction":  {"rustfs", "kill -ILL $$", []string{"CPU 不支持"}},
		"crash":                {"redis", "kill -SEGV $$", []string{"异常终止"}},
		"exit code":            {"minio", "echo broken build; exit 3", []string{"退出码 3", "试运行输出：broken build"}},
		"cdm missing library":  {"cdm", linker, []string{"cdm_server 无法", "缺少动态库 libssl.so.1.1，"}},
		"cdm crash":            {"cdm", "kill -ILL $$", []string{"CPU 不支持"}},
		"cdm page size":        {"cdm", "echo '<jemalloc>: Unsupported system page size'; exit 1", []string{"内存页"}},
		"interpreter":          {"redis", "", []string{"动态加载器"}},
	} {
		t.Run(name, func(t *testing.T) {
			script := "#!/bin/sh\n" + tc.script + "\n"
			if tc.script == "" {
				script = "#!/no/such/interpreter\n"
			}
			c, dataDir, err := installScript(t, proto.BinaryServiceInstallPayload{Kind: tc.kind, Start: true}, script, 0o755)
			if err == nil {
				t.Fatal("program was accepted")
			}
			for _, want := range append(tc.want, "已取消部署") {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q misses %q", err, want)
				}
			}
			if strings.Contains(err.Error(), ".binary-install-") || strings.Count(err.Error(), "<jemalloc>") > 1 {
				t.Fatalf("error is not condensed: %q", err)
			}
			if entries, readErr := os.ReadDir(c.paths.AppsDir()); readErr != nil || len(entries) != 0 {
				t.Fatalf("rejected install left %v (%v)", entries, readErr)
			}
			if _, statErr := os.Stat(dataDir); !os.IsNotExist(statErr) {
				t.Fatalf("rejected install created the data directory: %v", statErr)
			}
			if _, getErr := c.mgr.Get("service"); getErr == nil {
				t.Fatal("rejected install registered a service")
			}
		})
	}
}

func TestTrialRunExplainsStartFailures(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		content string
		mode    os.FileMode
		want    string
	}{
		"wrong format":   {"\x00\x01\x02 not a program", 0o755, "不匹配"},
		"not executable": {"#!/bin/sh\n", 0o600, "noexec"},
	} {
		t.Run(name, func(t *testing.T) {
			program := filepath.Join(dir, "program")
			_ = os.Remove(program)
			if err := os.WriteFile(program, []byte(tc.content), tc.mode); err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"redis", "cdm"} {
				if err := runTrial(kind, program, dir, os.Environ()); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("%s: error = %v, want %q", kind, err, tc.want)
				}
			}
		})
	}
}

func TestTrialRunAcceptsWorkingPrograms(t *testing.T) {
	record := filepath.Join(t.TempDir(), "record")
	report := fmt.Sprintf(`echo "$*|$JP_TRIAL_VALUE|$LC_ALL|$(pwd)" > %q; echo x > stray; `, record)
	for name, tc := range map[string]struct{ kind, script string }{
		"version":          {"redis", report + "echo 'Redis server v=8.0.6'"},
		"endless output":   {"minio", report + "head -c 20000000 /dev/zero"},
		"cdm unknown flag": {"cdm", report + "echo 'Bad directive'; exit 1"},
	} {
		t.Run(name, func(t *testing.T) {
			_ = os.Remove(record)
			c, _, err := installScript(t, proto.BinaryServiceInstallPayload{Kind: tc.kind}, "#!/bin/sh\n"+tc.script+"\n", 0o755)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(record)
			if !strings.HasPrefix(string(data), "--version|from-machine|C|") || !strings.Contains(string(data), ".binary-install-") {
				t.Fatalf("trial ran as %q", data)
			}
			entries, err := os.ReadDir(c.paths.AppsDir())
			if err != nil || len(entries) != 1 {
				t.Fatalf("apps holds %v (%v)", entries, err)
			}
			if matches, _ := filepath.Glob(filepath.Join(c.paths.AppsDir(), "service", "*", "stray")); len(matches) != 0 {
				t.Fatalf("trial leftovers were installed: %v", matches)
			}
		})
	}
}

// A program that ignores --version and keeps running did load; it must be ended
// together with its children, not left behind or waited for.
func TestTrialRunEndsProgramsThatKeepRunning(t *testing.T) {
	old := trialTimeout
	trialTimeout = 3 * time.Second
	t.Cleanup(func() { trialTimeout = old })
	record := filepath.Join(t.TempDir(), "pids")
	started := time.Now()
	if _, _, err := installScript(t, proto.BinaryServiceInstallPayload{Kind: "redis"}, fmt.Sprintf("#!/bin/sh\nsleep 60 &\necho \"$$ $!\" > %q\nwait\n", record), 0o755); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("install took %s", elapsed)
	}
	data, err := os.ReadFile(record)
	fields := strings.Fields(string(data))
	if err != nil || len(fields) != 2 {
		t.Fatalf("program did not run: %q %v", data, err)
	}
	for _, field := range fields {
		pid, _ := strconv.Atoi(field)
		gone := false
		for deadline := time.Now().Add(3 * time.Second); !gone && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			gone = syscall.Kill(pid, 0) == syscall.ESRCH
		}
		if !gone {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("process %d survived the trial", pid)
		}
	}
}

func TestBoundedOutputKeepsTheBeginning(t *testing.T) {
	out := &boundedOutput{limit: 5}
	for _, part := range []string{"abc", "defgh", "ijk"} {
		if n, err := out.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	// io.Copy, as used by os/exec, must not find a way around the limit.
	if n, err := io.Copy(out, io.LimitReader(strings.NewReader("lmnop"), 5)); n != 5 || err != nil {
		t.Fatalf("Copy = %d, %v", n, err)
	}
	if out.buf.String() != "abcde" {
		t.Fatalf("kept %q", out.buf.String())
	}
	if summary := trialSummary(strings.Repeat("长", 500)); len([]rune(summary)) != 401 {
		t.Fatalf("summary has %d runes", len([]rune(summary)))
	}
	if summary := trialSummary("a\x1b[0m\n\na2\na2\nb\nc\nd\n"); summary != "a [0m / a2 / b / c" {
		t.Fatalf("summary = %q", summary)
	}
}
