//go:build windows

package server

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func configureUpgradeDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

func upgradeProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// Access denied must not be mistaken for proof that a process exited.
		return err == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseHandle(handle)
	var status uint32
	if err := windows.GetExitCodeProcess(handle, &status); err != nil {
		return true
	}
	return status == 259 // STILL_ACTIVE, supported on Windows 7.
}

func upgradeModeSupport(mode string) (bool, string) {
	if mode == "foreground" || mode == "service" {
		return true, ""
	}
	return false, "不支持的控制端启动方式"
}

func spawnUpgradeHelperProcess(planPath string, p *UpgradePlan) error {
	_, err := startDetachedUpgradeCommand(p, p.Helper, []string{"_finish-upgrade", "--plan", planPath}, false)
	return err
}
