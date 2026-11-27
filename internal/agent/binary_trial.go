package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	"jarpilot/internal/logfile"
	"jarpilot/internal/upgradebackup"
)

const trialOutputLimit = 16 << 10

// Overridable in tests.
var (
	trialProgram = runTrial
	trialTimeout = 15 * time.Second
)

var (
	missingLibrary = regexp.MustCompile(`error while loading shared libraries: ([^\s:]+): cannot open shared object file|Error loading shared library ([^\s:]+): No such file|Library not loaded: (\S+)`)
	oldLibrary     = regexp.MustCompile("version [`'\"]([A-Za-z0-9_.]+)['\"] not found")
)

// trialRun executes a staged program once with --version, in the environment
// the service will get, so that one this machine cannot run is rejected with
// the reason instead of being registered and failing at every start.
func (c *Connector) trialRun(kind, program, staging string) error {
	machineEnv, err := readMachineEnv(c.paths)
	if err != nil {
		return fmt.Errorf("读取机器环境变量失败: %w", err)
	}
	workDir := filepath.Join(staging, "trial")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		return err
	}
	// Loader messages are matched below, so keep them untranslated.
	return trialProgram(kind, program, workDir, serviceEnvironment(machineEnv.Values, map[string]string{"LC_ALL": "C"}))
}

func runTrial(kind, program, workDir string, env []string) error {
	var output string
	var err error
	for attempt := 0; ; attempt++ {
		var finished bool
		output, finished, err = runVersion(kind, program, workDir, env)
		if !finished {
			// Still running: it loaded, which is all this checks.
			return nil
		}
		if !transientStartError(err) {
			break
		}
		if attempt == 20 {
			if errors.Is(err, os.ErrPermission) {
				break
			}
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	reason, conclusive := trialFailure(output, err)
	// Whether cdm_server knows --version is undocumented; its exit code alone
	// proves nothing.
	if reason == "" || kind == "cdm" && !conclusive {
		return nil
	}
	name := filepath.Base(program)
	text := fmt.Sprintf("%s 无法在目标机器上运行，已取消部署：%s", name, reason)
	if summary := trialSummary(strings.ReplaceAll(output, program, name)); summary != "" {
		text += "。试运行输出：" + summary
	}
	return errors.New(text)
}

// runVersion reports finished=false when the program was still running at the
// deadline and had to be killed.
func runVersion(kind, program, workDir string, env []string) (output string, finished bool, err error) {
	timeout := trialTimeout
	if kind == "cdm" && timeout > 5*time.Second {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out := &boundedOutput{limit: trialOutputLimit}
	cmd := exec.CommandContext(ctx, program, "--version")
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = workDir, env, out, out
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = 3 * time.Second
	applySysProcAttr(cmd)
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", false, nil
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		// Exited successfully; a child merely kept the output open.
		err = nil
	}
	return out.buf.String(), true, err
}

// transientStartError recognises a file that is briefly held open: by a
// concurrent fork that inherited the write handle, or by a virus scanner.
func transientStartError(err error) bool {
	if errors.Is(err, syscall.ETXTBSY) {
		return true
	}
	var errno syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &errno) && (errno == 5 || errno == 32)
}

// trialFailure explains a failed trial; reason is empty if it succeeded.
// conclusive means the program cannot run here, whatever its arguments.
func trialFailure(output string, err error) (reason string, conclusive bool) {
	if strings.Contains(output, "Unsupported system page size") {
		return fmt.Sprintf("目标机器的内存页是 %d KB，程序按更小的内存页编译，请换用支持 %d KB 内存页的版本", os.Getpagesize()/1024, os.Getpagesize()/1024), true
	}
	if err == nil {
		return "", false
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return trialStartFailure(err), true
	}
	if m := oldLibrary.FindStringSubmatch(output); m != nil {
		return fmt.Sprintf("系统库版本过低，缺少 %s，请换用为目标系统版本编译的程序", m[1]), true
	}
	if m := missingLibrary.FindStringSubmatch(output); m != nil {
		return fmt.Sprintf("缺少动态库 %s，请先在目标机器上安装，或换用静态编译的程序", m[1]+m[2]+m[3]), true
	}
	const oldCPU = "目标机器的 CPU 不支持程序使用的指令，请换用面向更旧 CPU 的版本"
	for _, text := range []string{"CPU does not support", "CPU ISA level is lower", "microarchitecture support"} {
		if strings.Contains(output, text) {
			return oldCPU, true
		}
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		if status.Signal() == syscall.SIGILL {
			return oldCPU, true
		}
		return fmt.Sprintf("试运行时异常终止（%s）", status.Signal()), true
	}
	code := exit.ExitCode()
	if runtime.GOOS == "windows" {
		switch status := uint32(code); {
		case status == 0xC0000135:
			return "缺少 DLL，请确认安装包中的 DLL 齐全，或安装所需的 VC++ 运行库", true
		case status == 0xC000007B:
			return "程序与 DLL 的位数不一致，或 DLL 已损坏", true
		case status == 0xC0000139:
			return "Windows 版本过低或 DLL 版本不符，缺少程序需要的系统函数", true
		case status == 0xC000001D:
			return oldCPU, true
		case status>>28 == 0xC:
			return fmt.Sprintf("试运行时异常终止（0x%08X）", status), true
		}
	}
	// Loaders and shells exit with 127 when the program itself never ran.
	return fmt.Sprintf("试运行失败，退出码 %d", code), code == 127
}

func trialStartFailure(err error) string {
	// The staging path means nothing to the reader and is about to be removed.
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	var errno syscall.Errno
	switch {
	case upgradebackup.FileInfected(err):
		return fmt.Sprintf("杀毒软件（Windows 上通常是 Microsoft Defender）把程序判定为病毒或潜在不需要的软件，不允许运行（%v）；确认程序可信后，在“Windows 安全中心 → 病毒和威胁防护 → 保护历史记录”里找到这条记录选择“允许在设备上”，或把 Agent 数据目录加入排除项，再重试", err)
	case errors.Is(err, os.ErrPermission):
		return fmt.Sprintf("系统不允许执行（%v），请检查 Agent 数据目录所在磁盘是否以 noexec 挂载，或被 SELinux、杀毒软件拦截", err)
	case errors.Is(err, syscall.ENOEXEC), runtime.GOOS == "windows" && errors.As(err, &errno) && (errno == 193 || errno == 216):
		return fmt.Sprintf("程序与目标机器的系统版本或 CPU 不匹配，或文件不完整（%v）", err)
	case errors.Is(err, os.ErrNotExist):
		return fmt.Sprintf("缺少程序需要的动态加载器或解释器，通常是按另一种系统（如 glibc 与 musl）或位数编译（%v）", err)
	}
	return err.Error()
}

// trialSummary condenses the program's output to what fits in one message. The
// cause comes first: Redis, for example, follows it with a crash report.
func trialSummary(output string) string {
	lines := strings.Split(output, "\n")
	logfile.Decode(lines, "auto")
	var kept []string
	for _, line := range lines {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, line))
		if line == "" || len(kept) > 0 && kept[len(kept)-1] == line {
			continue
		}
		if kept = append(kept, line); len(kept) == 4 {
			break
		}
	}
	text := []rune(strings.Join(kept, " / "))
	if len(text) > 400 {
		return string(text[:400]) + "…"
	}
	return string(text)
}

// boundedOutput keeps the beginning of what is written to it. The buffer is not
// embedded: its ReadFrom would let io.Copy bypass the limit.
type boundedOutput struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		if room > len(p) {
			room = len(p)
		}
		b.buf.Write(p[:room])
	}
	return len(p), nil
}

// retryWindows repeats a file operation for a moment on Windows, where a
// program that just ended can keep its file, and thus the directory, in use.
func retryWindows(op func() error) error {
	err := op()
	for i := 0; err != nil && runtime.GOOS == "windows" && i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		err = op()
	}
	return err
}
