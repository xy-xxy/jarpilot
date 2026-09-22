package agent

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func processIdentity(pid int) (string, error) {
	if pid <= 0 || uint64(pid) > 1<<32-1 {
		return "", os.ErrNotExist
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return "", os.ErrNotExist
	}
	if err != nil {
		return "", fmt.Errorf("查询进程身份失败: %w", err)
	}
	defer windows.CloseHandle(handle)
	state, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return "", fmt.Errorf("查询进程状态失败: %w", err)
	}
	if state == windows.WAIT_OBJECT_0 {
		return "", os.ErrNotExist
	}
	if state != uint32(windows.WAIT_TIMEOUT) {
		return "", fmt.Errorf("进程状态无效: %d", state)
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return "", fmt.Errorf("查询进程创建时间失败: %w", err)
	}
	start := uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)
	if start == 0 {
		return "", fmt.Errorf("进程创建时间为空")
	}
	return fmt.Sprintf("windows:%d:%d", pid, start), nil
}
