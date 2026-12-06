//go:build !linux

package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"time"

	"jarpilot/internal/sysinfo"
)

func newSysPkgHost() sysPkgHost {
	unsupported := errors.New("仅支持 Linux 机器安装系统包")
	return sysPkgHost{
		goos:        runtime.GOOS,
		goarch:      runtime.GOARCH,
		machineArch: linuxMachineArch(runtime.GOARCH),
		geteuid:     func() int { return -1 },
		identity:    sysinfo.Identity,
		lookPath:    func(string) (string, error) { return "", unsupported },
		statFile:    os.Stat,
		runCmd: func(context.Context, string, []string, string, ...string) (sysPkgCmdResult, error) {
			return sysPkgCmdResult{ExitCode: -1}, unsupported
		},
		streamCmd: func(context.Context, string, []string, io.Writer, string, ...string) (int, error) {
			return -1, unsupported
		},
		now: time.Now,
	}
}
