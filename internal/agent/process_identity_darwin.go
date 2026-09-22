package agent

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

func processIdentity(pid int) (string, error) {
	if pid <= 0 {
		return "", os.ErrNotExist
	}
	raw, err := unix.SysctlRaw("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) {
		return "", os.ErrNotExist
	}
	if err != nil {
		return "", fmt.Errorf("查询进程身份失败: %w", err)
	}
	if len(raw) == 0 {
		return "", os.ErrNotExist
	}
	if len(raw) != unix.SizeofKinfoProc {
		return "", fmt.Errorf("进程身份信息长度无效: %d", len(raw))
	}
	var info unix.KinfoProc
	copy((*[unix.SizeofKinfoProc]byte)(unsafe.Pointer(&info))[:], raw)
	if info.Proc.P_stat == 5 {
		return "", os.ErrNotExist
	} // SZOMB in sys/proc.h.
	if int(info.Proc.P_pid) != pid || info.Proc.P_starttime.Sec <= 0 {
		return "", fmt.Errorf("进程身份信息无效")
	}
	return fmt.Sprintf("darwin:%d:%d:%d", pid, info.Proc.P_starttime.Sec, info.Proc.P_starttime.Usec), nil
}
