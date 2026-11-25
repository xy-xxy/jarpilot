//go:build windows

package agent

import (
	"context"
	"fmt"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

var agentIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

func prepareAgentPreservePlatform(mode string) error {
	if mode != "foreground" && mode != "service" {
		return fmt.Errorf("未知 Agent 启动方式 %q", mode)
	}
	process, err := windows.GetCurrentProcess()
	if err != nil {
		return err
	}
	var inJob int32
	ok, _, callErr := agentIsProcessInJob.Call(uintptr(process), 0, uintptr(unsafe.Pointer(&inJob)))
	if ok == 0 {
		return fmt.Errorf("无法确认 Windows Job Object 状态，拒绝升级以保护业务: %w", callErr)
	}
	if inJob != 0 {
		return fmt.Errorf("Agent 受 Windows Job Object 管理，不能保证退出后业务进程存活，拒绝在线升级；请改用标准 Windows 服务或安排维护窗口")
	}
	return nil
}

func configureAgentUpgradeDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

func spawnAgentUpgradeHelperProcess(helper, dataDir, mode string, args []string) error {
	return startAgentUpgradeDetached(helper, args, dataDir, false)
}

func restartAgentUpgradePlatform(ctx context.Context, helper, dataDir string, _ int, _ time.Time) error {
	return restartAgentUpgradeService(ctx, helper, dataDir, runAgentUpgradeCommand, agentUpgradeServiceRunning)
}

func agentUpgradeServiceRunning(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	manager, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer manager.Disconnect()
	s, err := manager.OpenService("jarpilot-agent")
	if err != nil {
		return false
	}
	defer s.Close()
	status, err := s.Query()
	return err == nil && status.State == svc.Running
}
