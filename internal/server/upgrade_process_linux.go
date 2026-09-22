//go:build linux

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/kardianos/service"
)

func upgradeModeSupport(mode string) (bool, string) {
	if mode == "foreground" {
		return true, ""
	}
	if mode != "service" || service.Platform() != "linux-systemd" {
		return false, "在线升级的 Linux 系统服务模式仅支持 systemd"
	}
	if os.Geteuid() != 0 {
		return false, "系统服务在线升级需要 root 权限；不支持 systemd 用户服务"
	}
	for _, command := range []string{"systemd-run", "systemctl"} {
		if _, err := exec.LookPath(command); err != nil {
			return false, "系统服务在线升级缺少 " + command
		}
	}
	return true, ""
}

func spawnUpgradeHelperProcess(planPath string, p *UpgradePlan) error {
	if p.Mode == "foreground" {
		_, err := startDetachedUpgradeCommand(p, p.Helper, []string{"_finish-upgrade", "--plan", planPath}, false)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), upgradeCommandTimeout)
	defer cancel()
	// A child in the server's own cgroup would be killed by systemctl stop.
	cmd := exec.CommandContext(ctx, "systemd-run", "--unit=jarpilot-server-upgrade-"+p.ID,
		"--property=Type=oneshot", "--property=TimeoutStartSec=300", "--no-block", p.Helper, "_finish-upgrade", "--plan", planPath)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("启动独立 systemd 升级任务失败: %w", err)
	}
	return nil
}
