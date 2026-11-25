//go:build linux

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kardianos/service"
)

func prepareAgentPreservePlatform(mode string) error {
	if mode == "foreground" {
		return nil
	}
	if mode != "service" || service.Platform() != "linux-systemd" || os.Geteuid() != 0 {
		return fmt.Errorf("保留业务进程的 Agent 升级仅支持 root 运行的 systemd 系统服务")
	}
	for _, name := range []string{"systemctl", "systemd-run"} {
		if _, err := exec.LookPath(name); err != nil {
			return fmt.Errorf("保留业务进程的 Agent 升级缺少 %s", name)
		}
	}
	out, err := runAgentUpgradeCommand(context.Background(), "systemctl", "show", agentSystemdUnit, "--property=MainPID")
	if err != nil || strings.TrimPrefix(strings.TrimSpace(string(out)), "MainPID=") != strconv.Itoa(os.Getpid()) {
		return fmt.Errorf("当前进程不是 jarpilot-agent.service 的 MainPID，拒绝修改其他服务或承诺保留业务")
	}
	return ensureAgentSystemdPreserve("/etc/systemd/system/jarpilot-agent.service.d", runAgentUpgradeCommand)
}

func configureAgentUpgradeDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func spawnAgentUpgradeHelperProcess(helper, dataDir, mode string, args []string) error {
	if mode == "foreground" {
		return startAgentUpgradeDetached(helper, args, dataDir, false)
	}
	id, err := agentUpgradeUnitID()
	if err != nil {
		return err
	}
	_, err = runAgentUpgradeCommand(context.Background(), "systemd-run", agentSystemdHelperArgs(id, helper, args)...)
	return err
}

func restartAgentUpgradePlatform(ctx context.Context, helper, dataDir string, oldPID int, handedOff time.Time) error {
	return restartAgentSystemd(ctx, helper, dataDir, oldPID, handedOff, runAgentUpgradeCommand, 200*time.Millisecond)
}
