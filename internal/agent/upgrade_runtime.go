package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kardianos/service"
	"jarpilot/internal/upgradebackup"
)

const agentUpgradeCommandTimeout = 20 * time.Second

var agentUpgradeHelperSuffix = regexp.MustCompile(`^[a-f0-9]{32}(\.exe)?$`)

func agentUpgradeMode() string {
	if os.Getenv("JARPILOT_AGENT_LAUNCH_MODE") == "foreground" || service.Interactive() {
		return "foreground"
	}
	return "service"
}

func prepareAgentPreserveRuntime() error {
	return prepareAgentPreservePlatform(agentUpgradeMode())
}

type agentUpgradeCommand func(context.Context, string, ...string) ([]byte, error)

// Bound captured command output as well as execution time.
type agentUpgradeOutput struct{ data []byte }

func (w *agentUpgradeOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 64*1024 - len(w.data); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		w.data = append(w.data, p...)
	}
	return n, nil
}

func runAgentUpgradeCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, agentUpgradeCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var output agentUpgradeOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	if err != nil {
		return output.data, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(output.data)))
	}
	return output.data, nil
}

func agentUpgradeLog(dataDir string) (*os.File, error) {
	dir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "agent-upgrade.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

func validateAgentUpgradePaths(helper, exe, dataDir string) error {
	if !filepath.IsAbs(helper) || !filepath.IsAbs(exe) || !filepath.IsAbs(dataDir) {
		return fmt.Errorf("升级辅助程序、目标程序和数据目录必须是绝对路径")
	}
	if filepath.Clean(filepath.Dir(helper)) != filepath.Clean(filepath.Dir(exe)) {
		return fmt.Errorf("升级辅助程序必须位于目标程序所在目录")
	}
	prefix := filepath.Base(exe) + ".upgrade-helper-"
	if !strings.HasPrefix(filepath.Base(helper), prefix) || !agentUpgradeHelperSuffix.MatchString(strings.TrimPrefix(filepath.Base(helper), prefix)) {
		return fmt.Errorf("升级辅助程序名称无效")
	}
	for _, path := range []string{helper, exe} {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("升级程序必须是普通文件且不能为符号链接: %s", path)
		}
	}
	return nil
}

func spawnAgentUpgradeHelper(helper, exe, dataDir string, parentPID int, mode string) error {
	if parentPID != os.Getpid() {
		return fmt.Errorf("升级父进程必须是当前 Agent")
	}
	if mode != "foreground" && mode != "service" {
		return fmt.Errorf("未知 Agent 启动方式 %q", mode)
	}
	if err := validateAgentUpgradePaths(helper, exe, dataDir); err != nil {
		return err
	}
	if _, err := os.Lstat(helper + ".ready"); !os.IsNotExist(err) {
		return fmt.Errorf("升级辅助程序就绪标记已存在或无法访问")
	}
	identity, err := processIdentity(parentPID)
	if err != nil {
		return fmt.Errorf("无法确认升级父进程身份: %w", err)
	}
	args := []string{"_restart-agent", "--target", exe, "--data-dir", dataDir,
		"--parent-pid", strconv.Itoa(parentPID), "--parent-identity", identity, "--mode", mode}
	if err := spawnAgentUpgradeHelperProcess(helper, dataDir, mode, args); err != nil {
		return err
	}
	// The caller must not exit before the detached helper has validated its inputs.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return waitAgentUpgradeMarker(ctx, helper+".ready", identity)
}

func waitAgentUpgradeMarker(ctx context.Context, path, want string) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if string(data) != want {
				return fmt.Errorf("升级辅助程序就绪标记不匹配")
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("升级辅助程序未就绪: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// RunAgentUpgradeHelper never signals or kills the parent or any business PID.
// The identity is mandatory even though variadic for the CLI's wiring convenience.
func RunAgentUpgradeHelper(exe, dataDir string, parentPID int, mode string, parentIdentities ...string) error {
	if parentPID <= 0 || parentPID == os.Getpid() || len(parentIdentities) != 1 || parentIdentities[0] == "" {
		return fmt.Errorf("缺少有效的升级父进程身份")
	}
	if mode != "foreground" && mode != "service" {
		return fmt.Errorf("未知 Agent 启动方式 %q", mode)
	}
	helper, err := os.Executable()
	if err != nil {
		return err
	}
	helper, err = filepath.EvalSymlinks(helper)
	if err != nil {
		return err
	}
	if err := validateAgentUpgradePaths(helper, exe, dataDir); err != nil {
		return err
	}
	logFile, err := agentUpgradeLog(dataDir)
	if err != nil {
		return err
	}
	defer logFile.Close()
	run := func() error {
		// The old Agent exits only after it has seen the marker.
		handedOff := time.Now()
		if err := writeAgentUpgradeMarker(helper+".ready", parentIdentities[0]); err != nil {
			return err
		}
		defer os.Remove(helper + ".ready")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err = waitAgentUpgradeParent(ctx, parentPID, parentIdentities[0], processIdentity)
		cancel()
		if err != nil {
			return err
		}
		if mode == "foreground" {
			return startAgentUpgradeDetached(exe, []string{"run", "--data-dir", dataDir}, dataDir, true)
		}
		ctx, cancel = context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return restartAgentUpgradePlatform(ctx, helper, dataDir, parentPID, handedOff)
	}
	err = run()
	if err != nil {
		fmt.Fprintf(logFile, "%s Agent 升级重新启动失败（未停止任何业务进程）: %v\n", time.Now().Format(time.RFC3339), err)
	} else {
		fmt.Fprintf(logFile, "%s Agent 升级重新启动已发起，数据目录 %s\n", time.Now().Format(time.RFC3339), dataDir)
		id := strings.TrimSuffix(strings.TrimPrefix(helper, exe+".upgrade-helper-"), ".exe")
		backup := exe + ".old-" + id
		if removed, err := upgradebackup.Prune(exe, 10, backup); err != nil {
			fmt.Fprintf(logFile, "Agent 旧版本备份清理失败: %v\n", err)
		} else if removed > 0 {
			fmt.Fprintf(logFile, "Agent 已清理 %d 份旧版本备份，保留最近 10 份\n", removed)
		}
	}
	return err
}

func writeAgentUpgradeMarker(path, identity string) error {
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return fmt.Errorf("升级辅助程序就绪标记已存在或无法访问")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".agent-helper-ready-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := io.WriteString(f, identity); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func waitAgentUpgradeParent(ctx context.Context, pid int, want string, identity func(int) (string, error)) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		got, err := identity(pid)
		if errors.Is(err, os.ErrNotExist) || err == nil && got != want {
			return nil
		}
		if err != nil {
			return fmt.Errorf("无法确认旧 Agent 已退出: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待旧 Agent 退出超时: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func restartAgentUpgradeService(ctx context.Context, helper, dataDir string, run agentUpgradeCommand, running func(context.Context) bool) error {
	var last error
	for {
		if running(ctx) {
			return nil // A service manager may already have restarted the Agent.
		}
		_, last = run(ctx, helper, "start", "--data-dir", dataDir)
		if last == nil || running(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("启动 Agent 系统服务超时: %v: %w", last, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

func startAgentUpgradeDetached(exe string, args []string, dataDir string, foreground bool) error {
	f, err := agentUpgradeLog(dataDir)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.Env = agentUpgradeEnvironment(os.Environ(), foreground)
	configureAgentUpgradeDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func agentUpgradeEnvironment(env []string, foreground bool) []string {
	out := make([]string, 0, len(env)+1)
	for _, value := range env {
		key := strings.SplitN(value, "=", 2)[0]
		if !strings.EqualFold(key, "JARPILOT_AGENT_LAUNCH_MODE") {
			out = append(out, value)
		}
	}
	if foreground {
		out = append(out, "JARPILOT_AGENT_LAUNCH_MODE=foreground")
	}
	return out
}

func agentUpgradeUnitID() (string, error) {
	var data [12]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return "jarpilot-agent-upgrade-" + hex.EncodeToString(data[:]), nil
}
