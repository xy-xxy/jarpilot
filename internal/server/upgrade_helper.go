package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/kardianos/service"
	"jarpilot/internal/upgradebackup"
)

const (
	upgradeCommitTimeout  = 30 * time.Second
	upgradeExitTimeout    = 30 * time.Second
	upgradeReadyTimeout   = 30 * time.Second
	upgradeCommandTimeout = 20 * time.Second
)

var upgradeIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

// upgradeChild retains the actual child handle: rollback must never kill a PID
// obtained from a journal or a readiness file.
type upgradeChild struct {
	pid     int
	process *os.Process
	done    <-chan struct{}
}

type upgradeHelperOps struct {
	executable  func() (string, error)
	save        func(string, *UpgradePlan) error
	rename      func(string, string) error
	restore     func(string, string) error
	waitMarker  func(string, string, time.Duration) error
	waitExit    func(int, time.Duration) error
	stopService func(*UpgradePlan) error
	start       func(*UpgradePlan) (*upgradeChild, error)
	stop        func(*UpgradePlan, *upgradeChild) error
	waitReady   func(string, *UpgradePlan, *upgradeChild) (*upgradeReady, error)
}

func defaultUpgradeHelperOps() upgradeHelperOps {
	return upgradeHelperOps{
		executable: os.Executable, save: saveCurrentUpgradePlan, rename: renameUpgradeFile,
		restore:    restoreUpgradeFile,
		waitMarker: waitUpgradeMarker, waitExit: waitUpgradeProcessExit,
		stopService: stopUpgradeService, start: startUpgradeTarget,
		stop: stopUpgradeTarget, waitReady: waitUpgradeReady,
	}
}

// SpawnUpgradeHelper returns only after the independent helper has validated the
// plan and acknowledged it. Until the separate commit marker arrives it may not
// stop the server or rename its executable.
func SpawnUpgradeHelper(planPath string, p *UpgradePlan) error {
	if err := validateUpgradeHelperPlan(planPath, p); err != nil {
		return err
	}
	if p.ParentPID != os.Getpid() {
		return fmt.Errorf("升级父进程与当前控制端不一致")
	}
	if ok, reason := upgradeModeSupport(p.Mode); !ok {
		return fmt.Errorf("%s", reason)
	}
	if err := spawnUpgradeHelperProcess(planPath, p); err != nil {
		return err
	}
	return waitUpgradeMarker(planPath+".helper-ready", p.ID, 10*time.Second)
}

// upgradeSystemdHelperArgs uses no option but --unit: systemd 219 (CentOS 7)
// knows neither --no-block nor any of the service properties, and a simple
// service makes systemd-run return as soon as the helper runs.
func upgradeSystemdHelperArgs(planPath string, p *UpgradePlan) []string {
	return []string{"--unit=jarpilot-server-upgrade-" + p.ID, p.Helper, "_finish-upgrade", "--plan", planPath}
}

func RunUpgradeHelper(planPath string) error {
	return runUpgradeHelperWithOps(planPath, defaultUpgradeHelperOps())
}

func runUpgradeHelperWithOps(planPath string, ops upgradeHelperOps) error {
	p, err := loadUpgradePlan(planPath)
	if err != nil {
		return fmt.Errorf("读取升级计划失败: %w", err)
	}
	fail := func(cause error) error {
		p.State, p.Message = "failed", cause.Error()
		if err := ops.save(planPath, p); err != nil {
			return fmt.Errorf("%v；保存升级状态失败: %w", cause, err)
		}
		return cause
	}
	if err := validateUpgradeHelperPlan(planPath, p); err != nil {
		return err
	}
	exe, err := ops.executable()
	if err != nil {
		return fmt.Errorf("无法确认升级辅助程序: %w", err)
	}
	actual, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	expected, err := filepath.EvalSymlinks(p.Helper)
	if err != nil || !sameUpgradePath(actual, expected) {
		// A delayed helper from an earlier attempt can see a newer journal.
		// It must not mark another helper's transaction as failed.
		return fmt.Errorf("当前程序不是计划指定的升级辅助程序")
	}
	if p.ParentPID == os.Getpid() {
		return fmt.Errorf("升级辅助程序不能替换自身")
	}
	// An accidental second invocation must not race the first helper or overwrite
	// its state. Each new transaction receives a distinct lock filename.
	lockPath := planPath + ".helper-" + p.ID + ".lock"
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("升级辅助程序已运行或无法获取锁: %w", err)
	}
	_ = lock.Close()
	defer os.Remove(lockPath)
	if err := atomicUpgradeFile(planPath+".helper-ready", []byte(p.ID)); err != nil {
		return fail(fmt.Errorf("写入辅助程序就绪标记失败: %w", err))
	}
	if err := ops.waitMarker(planPath+".commit", p.ID, upgradeCommitTimeout); err != nil {
		return fail(fmt.Errorf("等待升级提交失败，旧程序未替换: %w", err))
	}
	current, err := loadUpgradePlan(planPath)
	if err != nil || current.ID != p.ID || current.State != "preparing" {
		return fail(fmt.Errorf("升级计划已变更，旧程序未替换"))
	}
	if p.Mode == "service" {
		if err := ops.stopService(p); err != nil {
			return fail(fmt.Errorf("停止旧控制端服务失败，旧程序未替换: %w", err))
		}
	}
	if err := ops.waitExit(p.ParentPID, upgradeExitTimeout); err != nil {
		return fail(fmt.Errorf("旧控制端仍在运行，拒绝替换: %w", err))
	}
	// Validate again after the parent exited, before touching the working binary.
	if err := validateUpgradeHelperPlan(planPath, p); err != nil {
		return rollbackUpgrade(planPath, p, ops, nil, false, false, err)
	}
	// On Windows a scanner still reading the new program would make the swap
	// fail halfway; wait for it before touching the working binary.
	if err := upgradebackup.WaitReleased(time.Minute, p.Staged); err != nil {
		return rollbackUpgrade(planPath, p, ops, nil, false, false, fmt.Errorf("新控制端程序一直被其他进程占用（多为杀毒或安全软件正在扫描），旧程序未替换: %w", err))
	}
	if err := ops.rename(p.Target, p.Backup); err != nil {
		return rollbackUpgrade(planPath, p, ops, nil, false, false, fmt.Errorf("备份旧控制端失败: %w", err))
	}
	now := time.Now()
	_ = os.Chtimes(p.Backup, now, now)
	if err := ops.rename(p.Staged, p.Target); err != nil {
		return rollbackUpgrade(planPath, p, ops, nil, true, false, fmt.Errorf("替换控制端失败: %w", err))
	}
	p.State, p.RunID, p.Message = "restarting", p.ID+"-new", "正在启动并验证新控制端"
	if err := ops.save(planPath, p); err != nil {
		return rollbackUpgrade(planPath, p, ops, nil, true, false, fmt.Errorf("记录新版本启动状态失败: %w", err))
	}
	serverLog := NewPaths(p.DataDir).ServerLog()
	logStart := fileSize(serverLog)
	child, err := ops.start(p)
	if err != nil {
		return rollbackUpgrade(planPath, p, ops, child, true, true, fmt.Errorf("启动新控制端失败: %w", err))
	}
	if _, err := ops.waitReady(planPath, p, child); err != nil {
		cause := fmt.Errorf("新控制端未就绪: %w", err)
		if reason := startFailureLogged(serverLog, logStart); reason != "" {
			cause = fmt.Errorf("%v；新控制端日志：%s", cause, reason)
		}
		return rollbackUpgrade(planPath, p, ops, child, true, true, cause)
	}
	p.State, p.Message = "succeeded", "控制端升级成功，旧版本备份已保留"
	if err := ops.save(planPath, p); err != nil {
		return fail(fmt.Errorf("新控制端已运行，但保存成功状态失败: %w", err))
	}
	if removed, err := upgradebackup.Prune(p.Target, 10, p.Backup); err != nil {
		fmt.Fprintf(os.Stderr, "控制端旧版本备份清理失败: %v\n", err)
	} else if removed > 0 {
		fmt.Fprintf(os.Stderr, "控制端已清理 %d 份旧版本备份，保留最近 10 份\n", removed)
	}
	return nil
}

func rollbackUpgrade(planPath string, p *UpgradePlan, ops upgradeHelperOps, child *upgradeChild, backedUp, startAttempted bool, cause error) error {
	fail := func(detail error) error {
		p.State = "failed"
		p.Message = fmt.Sprintf("%v；回滚失败: %v；恢复文件保留在 %s 或 %s", cause, detail, p.Backup, p.Target)
		if err := ops.save(planPath, p); err != nil {
			return fmt.Errorf("%s；保存升级状态失败: %w", p.Message, err)
		}
		return fmt.Errorf("%s", p.Message)
	}
	if startAttempted {
		if err := ops.stop(p, child); err != nil {
			return fail(fmt.Errorf("无法确认新实例已停止，拒绝恢复文件: %w", err))
		}
	}
	if backedUp {
		if _, err := os.Lstat(p.Target); err == nil {
			failed := p.Staged
			if _, err := os.Lstat(failed); !os.IsNotExist(err) {
				failed = p.Target + ".failed-" + p.ID + "-" + fmt.Sprint(time.Now().UnixNano())
			}
			if err := ops.rename(p.Target, failed); err != nil {
				return fail(fmt.Errorf("保存失败的新版本失败: %w", err))
			}
		} else if !os.IsNotExist(err) {
			return fail(err)
		}
		// Keep Backup intact even if the old version also fails to restart.
		if err := ops.restore(p.Backup, p.Target); err != nil {
			return fail(fmt.Errorf("恢复旧控制端文件失败: %w", err))
		}
	}
	p.State, p.RunID = "rolling_back", p.ID+"-rollback"
	p.Message = fmt.Sprintf("%v；正在恢复并验证旧控制端", cause)
	if err := ops.save(planPath, p); err != nil {
		return fail(fmt.Errorf("记录回滚状态失败: %w", err))
	}
	old, err := ops.start(p)
	if err != nil {
		return fail(fmt.Errorf("旧控制端启动失败: %w", err))
	}
	if _, err := ops.waitReady(planPath, p, old); err != nil {
		// Only stop the rollback instance that this helper itself started.
		stopErr := ops.stop(p, old)
		if stopErr != nil {
			return fail(fmt.Errorf("旧控制端未就绪: %v；停止旧实例失败: %w", err, stopErr))
		}
		return fail(fmt.Errorf("旧控制端未就绪: %w", err))
	}
	p.State, p.Message = "rolled_back", fmt.Sprintf("%v；已自动回滚至 %s", cause, p.PreviousVersion)
	if err := ops.save(planPath, p); err != nil {
		return fail(fmt.Errorf("旧控制端已恢复，但保存回滚状态失败: %w", err))
	}
	return nil
}

func validateUpgradeHelperPlan(planPath string, p *UpgradePlan) error {
	if p == nil || !upgradeIDPattern.MatchString(p.ID) || p.ParentPID <= 0 || p.State != "preparing" ||
		(p.Mode != "foreground" && p.Mode != "service") || p.PreviousVersion == "" || p.NewVersion == "" {
		return fmt.Errorf("升级计划字段无效")
	}
	for _, path := range []string{planPath, p.Target, p.Staged, p.Backup, p.Helper, p.DataDir} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return fmt.Errorf("升级计划路径必须是规范绝对路径")
		}
	}
	if p.WorkDir != "" {
		info, err := os.Stat(p.WorkDir)
		if !filepath.IsAbs(p.WorkDir) || filepath.Clean(p.WorkDir) != p.WorkDir || err != nil || !info.IsDir() {
			return fmt.Errorf("升级计划工作目录无效")
		}
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	if planPath != filepath.Join(p.DataDir, "server-upgrade.json") || p.Staged != p.Target+".new-"+p.ID+suffix ||
		p.Backup != p.Target+".old-"+p.ID || p.Helper != p.Target+".upgrade-helper-"+p.ID+suffix {
		return fmt.Errorf("升级计划文件路径不匹配")
	}
	for _, path := range []string{p.Target, p.Staged, p.Helper} {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("升级文件不存在或不是普通文件: %s", path)
		}
	}
	if _, err := os.Lstat(p.Backup); !os.IsNotExist(err) {
		return fmt.Errorf("备份路径已存在或无法访问，拒绝覆盖: %s", p.Backup)
	}
	want, err := hex.DecodeString(p.SHA256)
	if err != nil || len(want) != sha256.Size {
		return fmt.Errorf("升级文件 SHA256 无效")
	}
	f, err := os.Open(p.Staged)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), p.SHA256) {
		return fmt.Errorf("暂存的升级文件 SHA256 已改变")
	}
	return nil
}

func sameUpgradePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func saveCurrentUpgradePlan(path string, p *UpgradePlan) error {
	current, err := loadUpgradePlan(path)
	if err != nil {
		return err
	}
	if current.ID != p.ID {
		return fmt.Errorf("升级计划已被新任务替换，拒绝覆盖状态")
	}
	return saveUpgradePlan(path, p)
}

func renameUpgradeFile(src, dst string) error {
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		return fmt.Errorf("目标文件已存在或无法访问: %s", dst)
	}
	return upgradebackup.Rename(src, dst, 30*time.Second)
}

func restoreUpgradeFile(src, dst string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".server-upgrade-restore-*")
	if err != nil {
		return err
	}
	path := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	defer os.Remove(path)
	if err := copyUpgradeFile(src, path, "", -1); err != nil {
		return err
	}
	return renameUpgradeFile(path, dst)
}

func waitUpgradeMarker(path, id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		data, err := os.ReadFile(path)
		if err == nil && string(data) == id {
			return nil
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待匹配当前升级任务的标记超时")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func waitUpgradeProcessExit(pid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for upgradeProcessAlive(pid) {
		if time.Now().After(deadline) {
			return fmt.Errorf("等待进程 %d 退出超时", pid)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

func readUpgradeReady(path string) (*upgradeReady, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ready upgradeReady
	if err := json.Unmarshal(data, &ready); err != nil {
		return nil, err
	}
	return &ready, nil
}

func waitUpgradeReady(planPath string, p *UpgradePlan, child *upgradeChild) (*upgradeReady, error) {
	return waitUpgradeReadyFor(planPath, p, child, upgradeReadyTimeout)
}

func waitUpgradeReadyFor(planPath string, p *UpgradePlan, child *upgradeChild, timeout time.Duration) (*upgradeReady, error) {
	version := p.NewVersion
	if p.State == "rolling_back" {
		version = p.PreviousVersion
	}
	deadline := time.Now().Add(timeout)
	for {
		ready, err := readUpgradeReady(planPath + ".ready")
		if err == nil && ready.RunID == p.RunID && ready.Version == version && ready.PID > 0 &&
			(child == nil || child.pid == ready.PID) && upgradeProcessAlive(ready.PID) {
			return ready, nil
		}
		if child != nil {
			select {
			case <-child.done:
				return nil, fmt.Errorf("控制端进程在就绪前退出")
			default:
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待控制端版本 %s 就绪超时", version)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func upgradeLog(p *UpgradePlan) (*os.File, error) {
	dir := filepath.Join(p.DataDir, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "server-upgrade.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

func runUpgradeServiceCommand(p *UpgradePlan, action string) error {
	ctx, cancel := context.WithTimeout(context.Background(), upgradeCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Helper, action, "--data-dir", p.DataDir)
	log, err := upgradeLog(p)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("服务 %s 命令失败: %w", action, err)
	}
	return nil
}

func stopUpgradeService(p *UpgradePlan) error {
	err := runUpgradeServiceCommand(p, "stop")
	// Service.Stop implementations differ in whether they wait for Stopped.
	// Never restore executable files until the service manager confirms it.
	deadline := time.Now().Add(upgradeCommandTimeout)
	for {
		status, statusErr := boundedUpgradeServiceStatus(p, time.Until(deadline))
		if statusErr == nil && status == "stopped" {
			return nil
		}
		if err != nil {
			return err
		}
		if statusErr != nil {
			return statusErr
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("服务停止后仍未确认退出")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// UpgradeServiceStatus is run by the hidden status command in a bounded child,
// because the service library's external commands do not accept a context.
func UpgradeServiceStatus(dataDir string) (string, error) {
	svc, err := service.New(NewProgram(dataDir), ServiceConfig(dataDir))
	if err != nil {
		return "", err
	}
	status, err := svc.Status()
	if err != nil {
		return "", err
	}
	switch status {
	case service.StatusStopped:
		return "stopped", nil
	case service.StatusRunning:
		return "running", nil
	default:
		return "unknown", nil
	}
}

func boundedUpgradeServiceStatus(p *UpgradePlan, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		return "", fmt.Errorf("查询控制端服务状态超时")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Helper, "_upgrade-service-status", "--data-dir", p.DataDir)
	var output probeOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("查询控制端服务状态失败: %w", err)
	}
	return strings.TrimSpace(string(output.data)), nil
}

func startUpgradeTarget(p *UpgradePlan) (*upgradeChild, error) {
	if p.Mode == "service" {
		return nil, runUpgradeServiceCommand(p, "start")
	}
	return startDetachedUpgradeCommand(p, p.Target, []string{"run", "--data-dir", p.DataDir}, true)
}

func startDetachedUpgradeCommand(p *UpgradePlan, exe string, args []string, foreground bool) (*upgradeChild, error) {
	cmd := exec.Command(exe, args...)
	configureUpgradeDetached(cmd)
	cmd.Dir = filepath.Dir(p.Target)
	if p.WorkDir != "" {
		cmd.Dir = p.WorkDir
	}
	cmd.Env = os.Environ()
	if foreground {
		filtered := cmd.Env[:0]
		for _, value := range cmd.Env {
			if !strings.HasPrefix(value, "JARPILOT_LAUNCH_MODE=") {
				filtered = append(filtered, value)
			}
		}
		cmd.Env = append(filtered, "JARPILOT_LAUNCH_MODE=foreground")
	}
	log, err := upgradeLog(p)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	return &upgradeChild{pid: cmd.Process.Pid, process: cmd.Process, done: done}, nil
}

func stopUpgradeTarget(p *UpgradePlan, child *upgradeChild) error {
	if p.Mode == "service" {
		if err := stopUpgradeService(p); err != nil {
			return err
		}
		ready, err := readUpgradeReady(filepath.Join(p.DataDir, "server-upgrade.json.ready"))
		if err == nil && ready.RunID == p.RunID && ready.PID > 0 {
			return waitUpgradeProcessExit(ready.PID, upgradeExitTimeout)
		}
		return nil
	}
	if child == nil {
		return nil
	}
	if child.process == nil || child.pid <= 0 || child.process.Pid != child.pid || child.done == nil {
		return fmt.Errorf("无法确认本次启动的进程，拒绝终止未知进程")
	}
	select {
	case <-child.done:
		return nil
	default:
	}
	if err := child.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-child.done:
		return nil
	case <-time.After(upgradeExitTimeout):
		return fmt.Errorf("等待本次启动的进程停止超时")
	}
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// startFailureLogged is the last reason the Server wrote to server.log, after
// offset, for not starting or not listening; empty when it wrote none. Run as
// a system service the new Server's exit is seen by no one, and the upgrade
// would otherwise only report that it never became ready.
func startFailureLogged(path string, offset int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if fileSize(path) < offset { // rotated or cleared meanwhile
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return ""
	}
	data, _ := io.ReadAll(io.LimitReader(f, 256<<10))
	reason := ""
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "控制端启动失败: "); i >= 0 {
			reason = strings.TrimSpace(line[i+len("控制端启动失败: "):])
		} else if i := strings.Index(line, "HTTP 服务启动失败: "); i >= 0 {
			reason = strings.TrimSpace(line[i:])
		}
	}
	if r := []rune(reason); len(r) > 500 {
		reason = string(r[:500]) + "…"
	}
	return reason
}
