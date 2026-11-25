package agent

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	agentPreserveDropIn = "[Service]\nKillMode=process\n"
	agentSystemdUnit    = "jarpilot-agent.service"

	// Skipping the restart delay is only safe while its timer cannot fire:
	// restarting an Agent that systemd has already brought back would stop the
	// business processes it just took over. Longer than one command may take.
	agentSystemdRestartMargin = agentUpgradeCommandTimeout + 10*time.Second
)

type agentSystemdState struct {
	active, sub  string
	mainPID      int
	restartDelay time.Duration
}

func queryAgentSystemdState(ctx context.Context, run agentUpgradeCommand) (agentSystemdState, error) {
	var state agentSystemdState
	out, err := run(ctx, "systemctl", "show", agentSystemdUnit, "--property=ActiveState", "--property=SubState",
		"--property=MainPID", "--property=RestartUSec")
	if err != nil {
		return state, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "ActiveState":
			state.active = value
		case "SubState":
			state.sub = value
		case "MainPID":
			state.mainPID, _ = strconv.Atoi(value)
		case "RestartUSec":
			state.restartDelay = parseSystemdSpan(value)
		}
	}
	if state.active == "" {
		return state, fmt.Errorf("无法读取 Agent 系统服务状态")
	}
	return state, nil
}

// parseSystemdSpan reads the spans systemctl prints, such as "2min",
// "1min 30s", "1.500s" or "infinity". Anything else counts as no delay.
func parseSystemdSpan(value string) time.Duration {
	if value == "infinity" {
		return math.MaxInt64
	}
	var total time.Duration
	for _, field := range strings.Fields(value) {
		unitAt := strings.IndexFunc(field, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
		if unitAt <= 0 {
			return 0
		}
		unit, known := map[string]time.Duration{"us": time.Microsecond, "ms": time.Millisecond, "s": time.Second, "min": time.Minute,
			"h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour, "month": 30 * 24 * time.Hour, "y": 365 * 24 * time.Hour}[field[unitAt:]]
		number, err := strconv.ParseFloat(field[:unitAt], 64)
		if !known || err != nil || number*float64(unit) > math.MaxInt64/16 {
			return 0
		}
		total += time.Duration(number * float64(unit))
	}
	return total
}

// restartAgentSystemd brings the new Agent up once the old one has exited.
// systemd then waits RestartSec (two minutes in the installed unit) in the
// auto-restart state, where a start job stays queued until the timer fires and
// only a restart job takes effect at once. handedOff must not be later than the
// old Agent's exit.
func restartAgentSystemd(ctx context.Context, helper, dataDir string, oldPID int, handedOff time.Time, run agentUpgradeCommand, poll time.Duration) error {
	var last error
	skipped := false // only once: a crashing Agent must not exhaust the unit's start limit
	for {
		wait := poll
		state, err := queryAgentSystemdState(ctx, run)
		switch {
		case err != nil:
			last = err
		case state.active == "active" && state.mainPID > 0 && state.mainPID != oldPID:
			return nil
		case strings.HasPrefix(state.sub, "auto-restart"):
			left := state.restartDelay - agentSystemdRestartMargin - time.Since(handedOff)
			switch {
			case !skipped && left > 0:
				skipped = true
				_, last = run(ctx, "systemctl", "restart", agentSystemdUnit)
			case skipped && last == nil:
				return fmt.Errorf("新 Agent 启动后随即退出，systemd 稍后会再次启动，请检查 Agent 日志")
			case !skipped:
				// A short delay runs out by itself before it is worth skipping.
				last = fmt.Errorf("等待 systemd 自动启动 Agent")
			}
		case state.active == "inactive" || state.active == "failed":
			_, last = run(ctx, helper, "start", "--data-dir", dataDir)
			wait = 5 * poll
		default:
			last = fmt.Errorf("系统服务状态为 %s（%s）", state.active, state.sub)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("启动 Agent 系统服务超时: %v: %w", last, ctx.Err())
		case <-time.After(wait):
		}
	}
}

// agentSystemdHelperArgs uses no option but --unit: systemd 219 (CentOS 7) knows
// neither --no-block nor any of the service properties, and a simple service
// makes systemd-run return as soon as the helper runs. The helper bounds itself.
func agentSystemdHelperArgs(unit, helper string, args []string) []string {
	return append([]string{"--unit=" + unit, helper}, args...)
}

// Kept platform-independent so the migration can be verified with isolated
// files and a fake command runner, without touching any host service manager.
func ensureAgentSystemdPreserve(dir string, run agentUpgradeCommand) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*agentUpgradeCommandTimeout)
	defer cancel()
	query := func() (string, error) {
		out, err := run(ctx, "systemctl", "show", agentSystemdUnit, "--property=KillMode")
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
