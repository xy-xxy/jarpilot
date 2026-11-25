//go:build darwin

package agent

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	if mode != "service" || service.Platform() != "darwin-launchd" || os.Geteuid() != 0 {
		return fmt.Errorf("保留业务进程的 Agent 升级仅支持 root 运行的 launchd 系统服务")
	}
	if _, err := exec.LookPath("launchctl"); err != nil {
		return fmt.Errorf("保留业务进程的 Agent 升级缺少 launchctl")
	}
	data, err := os.ReadFile("/Library/LaunchDaemons/jarpilot-agent.plist")
	if err != nil {
		return fmt.Errorf("无法读取 Agent launchd 配置，拒绝升级: %w", err)
	}
	if !agentLaunchdPreservesChildren(data) {
		return fmt.Errorf("现有 launchd 服务缺少 AbandonProcessGroup=true，拒绝升级以保护业务；请先在维护窗口停止业务并用新版 Agent 重新注册服务")
	}
	out, err := runAgentUpgradeCommand(context.Background(), "launchctl", "print", "system/jarpilot-agent")
	if err != nil || !agentLaunchdLoadedPreservesChildren(out) {
		return fmt.Errorf("无法确认当前已加载的 launchd 服务启用了 AbandonProcessGroup；仅编辑 plist 不会生效，请在维护窗口重新注册/加载服务后升级")
	}
	pid := agentLaunchdPID.FindSubmatch(out)
	if len(pid) != 2 || string(pid[1]) != strconv.Itoa(os.Getpid()) {
		return fmt.Errorf("当前进程不是 system/jarpilot-agent 的主进程，拒绝升级以保护业务")
	}
	return nil
}

var agentLaunchdProperties = regexp.MustCompile(`(?m)^\s*properties = ([^\r\n]*)$`)

func agentLaunchdLoadedPreservesChildren(data []byte) bool {
	match := agentLaunchdProperties.FindSubmatch(data)
	if len(match) != 2 {
		return false
	}
	for _, item := range strings.Split(string(match[1]), "|") {
		if strings.TrimSpace(item) == "abandon process group" {
			return true
		}
	}
	return false
}

// Read only a top-level boolean; text in comments or nested dictionaries must
// not allow a legacy launchd job through the preservation preflight.
func agentLaunchdPreservesChildren(data []byte) bool {
	d := xml.NewDecoder(strings.NewReader(string(data)))
	depth := 0
	waiting, found := false, false
	for {
		token, err := d.Token()
		if err == io.EOF {
			return found && !waiting
		}
		if err != nil {
			return false
		}
		switch token := token.(type) {
		case xml.StartElement:
			depth++
			if depth != 3 {
				continue
			}
			if waiting {
				if token.Name.Local != "true" || found {
					return false
				}
				found, waiting = true, false
			} else if token.Name.Local == "key" {
				var key string
				if err := d.DecodeElement(&key, &token); err != nil {
					return false
				}
				depth--
				waiting = key == "AbandonProcessGroup"
			}
		case xml.EndElement:
			depth--
		}
	}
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
	f, err := agentUpgradeLog(dataDir)
	if err != nil {
		return err
	}
	_ = f.Close()
	logPath := filepath.Join(dataDir, "logs", "agent-upgrade.log")
	cmdArgs := []string{"submit", "-l", id, "-o", logPath, "-e", logPath, "--", helper}
	_, err = runAgentUpgradeCommand(context.Background(), "launchctl", append(cmdArgs, args...)...)
	return err
}

var agentLaunchdPID = regexp.MustCompile(`(?m)^\s*pid = ([1-9][0-9]*)\s*$`)

func restartAgentUpgradePlatform(ctx context.Context, helper, dataDir string, _ int, _ time.Time) error {
	return restartAgentUpgradeService(ctx, helper, dataDir, runAgentUpgradeCommand, agentUpgradeServiceRunning)
}

func agentUpgradeServiceRunning(ctx context.Context) bool {
	out, err := runAgentUpgradeCommand(ctx, "launchctl", "print", "system/jarpilot-agent")
	return err == nil && agentLaunchdPID.Match(out)
}
