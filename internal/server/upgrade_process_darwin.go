//go:build darwin

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/kardianos/service"
)

func upgradeModeSupport(mode string) (bool, string) {
	if mode == "foreground" {
		return true, ""
	}
	if mode != "service" || service.Platform() != "darwin-launchd" {
		return false, "在线升级的 macOS 系统服务模式仅支持 launchd"
	}
	if os.Geteuid() != 0 {
		return false, "系统服务在线升级需要 root 权限；不支持 LaunchAgent 用户服务"
	}
	if _, err := exec.LookPath("launchctl"); err != nil {
		return false, "系统服务在线升级缺少 launchctl"
	}
	return true, ""
}

func spawnUpgradeHelperProcess(planPath string, p *UpgradePlan) error {
	if p.Mode == "foreground" {
		_, err := startDetachedUpgradeCommand(p, p.Helper, []string{"_finish-upgrade", "--plan", planPath}, false)
		return err
	}
	log, err := upgradeLog(p)
	if err != nil {
		return err
	}
	_ = log.Close()
	logPath := filepath.Join(p.DataDir, "logs", "server-upgrade.log")
	ctx, cancel := context.WithTimeout(context.Background(), upgradeCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "launchctl", "submit", "-l", "jarpilot-server-upgrade-"+p.ID,
		"-o", logPath, "-e", logPath, "--", p.Helper, "_finish-upgrade", "--plan", planPath)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("启动独立 launchd 升级任务失败: %w", err)
	}
	return nil
}
