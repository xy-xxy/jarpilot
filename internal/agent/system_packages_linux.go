//go:build linux

package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"jarpilot/internal/sysinfo"
)

func newSysPkgHost() sysPkgHost {
	enterMount := false
	enterPID := false
	guardReason := ""

	ownMnt, err1 := os.Readlink("/proc/self/ns/mnt")
	hostMnt, err2 := os.Readlink("/proc/1/ns/mnt")
	if err1 == nil && err2 == nil && ownMnt != hostMnt {
		if _, err := lookupSystemBinary("", "nsenter"); err != nil {
			guardReason = "Agent 运行在独立的挂载空间且机器上没有 nsenter，无法安装系统包"
		} else {
			enterMount = true
			ownPID, pErr1 := os.Readlink("/proc/self/ns/pid")
			hostPID, pErr2 := os.Readlink("/proc/1/ns/pid")
			if pErr1 == nil && pErr2 == nil && ownPID != hostPID {
				enterPID = true
			}
		}
	}

	rootPrefix := ""
	if enterMount {
		rootPrefix = "/proc/1/root"
	}

	wrap := func(dir, name string, args []string) (string, string, []string) {
		resolved := name
		if !strings.Contains(name, "/") {
			if p, err := lookupSystemBinary(rootPrefix, name); err == nil {
				resolved = p
			}
		}
		if !enterMount {
			return dir, resolved, args
		}
		nsenterBin, err := lookupSystemBinary("", "nsenter")
		if err != nil {
			nsenterBin = "nsenter"
		}
		nsArgs := []string{"--target", "1", "--mount"}
		if enterPID {
			nsArgs = append(nsArgs, "--pid", "--fork")
		}
		if dir != "" {
			nsArgs = append(nsArgs, "--wd="+dir)
		}
		nsArgs = append(nsArgs, "--", resolved)
		nsArgs = append(nsArgs, args...)
		return "", nsenterBin, nsArgs
	}

	return sysPkgHost{
		goos:        runtime.GOOS,
		goarch:      runtime.GOARCH,
		machineArch: detectLinuxMachineArch(),
		geteuid:     os.Geteuid,
		identity:    sysinfo.Identity,
		lookPath: func(name string) (string, error) {
			return lookupSystemBinary(rootPrefix, name)
		},
		hostGuard: func() string {
			return guardReason
		},
		statFile: func(p string) (os.FileInfo, error) {
			if rootPrefix != "" && strings.HasPrefix(p, "/") {
				if info, err := os.Stat(filepath.Join(rootPrefix, p)); err == nil {
					return info, nil
				}
			}
			return os.Stat(p)
		},
		runCmd: func(ctx context.Context, dir string, env []string, name string, args ...string) (sysPkgCmdResult, error) {
			cmdDir, bin, finalArgs := wrap(dir, name, args)
			cmd := exec.CommandContext(ctx, bin, finalArgs...)
			cmd.Dir = cmdDir
			cmd.Env = buildSysPkgEnv(env)
			cmd.WaitDelay = 5 * time.Second
			var buf bytes.Buffer
			w := &limitedWriter{w: &buf, remaining: 512 << 10}
			cmd.Stdout = w
			cmd.Stderr = w
			err := cmd.Run()
			if ctx.Err() == context.DeadlineExceeded {
				return sysPkgCmdResult{Output: buf.String(), ExitCode: -1}, fmt.Errorf("%s 执行超时", filepath.Base(name))
			}
			code := 0
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					return sysPkgCmdResult{Output: buf.String(), ExitCode: -1}, err
				}
			}
			return sysPkgCmdResult{Output: buf.String(), ExitCode: code}, nil
		},
		streamCmd: func(ctx context.Context, dir string, env []string, out io.Writer, name string, args ...string) (int, error) {
			cmdDir, bin, finalArgs := wrap(dir, name, args)
			cmd := exec.CommandContext(ctx, bin, finalArgs...)
			cmd.Dir = cmdDir
			cmd.Env = buildSysPkgEnv(env)
			cmd.WaitDelay = 5 * time.Second
			cmd.Stdout = out
			cmd.Stderr = out
			err := cmd.Run()
			if ctx.Err() == context.DeadlineExceeded {
				return -1, fmt.Errorf("%s 安装执行超时", filepath.Base(name))
			}
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					return exitErr.ExitCode(), fmt.Errorf("%s 退出码 %d", filepath.Base(name), exitErr.ExitCode())
				}
				return -1, err
			}
			return 0, nil
		},
		now: time.Now,
	}
}

func detectLinuxMachineArch() string {
	var uts unix.Utsname
	if unix.Uname(&uts) == nil {
		if m := strings.TrimSpace(unix.ByteSliceToString(uts.Machine[:])); m != "" {
			return m
		}
	}
	return linuxMachineArch(runtime.GOARCH)
}

func lookupSystemBinary(rootPrefix, name string) (string, error) {
	for _, dir := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/usr/local/bin", "/usr/local/sbin"} {
		candidate := filepath.Join(dir, name)
		checkPath := candidate
		if rootPrefix != "" {
			checkPath = filepath.Join(rootPrefix, candidate)
		}
		if info, err := os.Stat(checkPath); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	if rootPrefix == "" {
		return exec.LookPath(name)
	}
	return "", fmt.Errorf("未找到命令 %s", name)
}

func buildSysPkgEnv(extra []string) []string {
	const requiredDirs = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	base := os.Environ()
	out := make([]string, 0, len(base)+len(extra)+2)
	hasPath := false
	for _, kv := range base {
		if strings.HasPrefix(kv, "LC_ALL=") || strings.HasPrefix(kv, "LANG=") || strings.HasPrefix(kv, "LANGUAGE=") {
			continue
		}
		if strings.HasPrefix(kv, "PATH=") {
			hasPath = true
			cur := strings.TrimPrefix(kv, "PATH=")
			if cur == "" {
				kv = "PATH=" + requiredDirs
			} else if !strings.Contains(cur, "/usr/sbin") || !strings.Contains(cur, "/sbin") {
				kv = "PATH=" + cur + ":" + requiredDirs
			}
		}
		out = append(out, kv)
	}
	if !hasPath {
		out = append(out, "PATH="+requiredDirs)
	}
	out = append(out, "LC_ALL=C", "LANG=C")
	out = append(out, extra...)
	return out
}
