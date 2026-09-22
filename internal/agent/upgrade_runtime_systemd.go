package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const agentPreserveDropIn = "[Service]\nKillMode=process\n"

// Kept platform-independent so the migration can be verified with isolated
// files and a fake command runner, without touching any host service manager.
func ensureAgentSystemdPreserve(dir string, run agentUpgradeCommand) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*agentUpgradeCommandTimeout)
	defer cancel()
	query := func() (string, error) {
		out, err := run(ctx, "systemctl", "show", "jarpilot-agent.service", "--property=KillMode")
		return strings.TrimPrefix(strings.TrimSpace(string(out)), "KillMode="), err
	}
	mode, err := query()
	if err != nil {
		return fmt.Errorf("无法确认 Agent 服务的 KillMode，拒绝升级: %w", err)
	}
	if mode == "process" {
		return nil
	}
	if mode == "" {
		return fmt.Errorf("Agent systemd 服务未加载，无法确认业务进程可存活")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, "99-jarpilot-preserve-children.conf")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("Agent 保留进程配置不是普通文件: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != agentPreserveDropIn {
			return fmt.Errorf("Agent 保留进程配置已有不同内容，请手动检查: %s", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, writeErr := f.WriteString(agentPreserveDropIn)
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if _, err := run(ctx, "systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("加载保留业务进程配置失败，拒绝升级: %w", err)
	}
	mode, err = query()
	if err != nil || mode != "process" {
		return fmt.Errorf("无法确认 KillMode=process 已生效，拒绝升级（当前 %q，错误 %v）", mode, err)
	}
	return nil
}
