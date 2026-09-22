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
	out, err := runAgentUpgradeCommand(context.Background(), "systemctl", "show", "jarpilot-agent.service", "--property=MainPID")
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
	cmdArgs := []string{"--unit=" + id, "--property=Type=oneshot", "--property=TimeoutStartSec=120", "--no-block", helper}
	_, err = runAgentUpgradeCommand(context.Background(), "systemd-run", append(cmdArgs, args...)...)
	return err
}

func agentUpgradeServiceRunning(ctx context.Context) bool {
	_, err := runAgentUpgradeCommand(ctx, "systemctl", "is-active", "--quiet", "jarpilot-agent.service")
	return err == nil
}
