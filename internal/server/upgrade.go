package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"jarpilot/internal/upgradebackup"
	"jarpilot/internal/version"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/kardianos/service"
)

var errUpgradeBusy = errors.New("控制端正在升级，请等待当前任务完成")

// UpgradePlan is a private journal shared with the detached restart helper.
// It deliberately contains no passwords or control tokens.
type UpgradePlan struct {
	ID              string    `json:"id"`
	State           string    `json:"state"`
	Message         string    `json:"message"`
	PreviousVersion string    `json:"previous_version"`
	NewVersion      string    `json:"new_version"`
	RequestedBy     string    `json:"requested_by,omitempty"`
	SHA256          string    `json:"sha256"`
	Target          string    `json:"target"`
	Staged          string    `json:"staged"`
	Backup          string    `json:"backup"`
	Helper          string    `json:"helper"`
	DataDir         string    `json:"data_dir"`
	WorkDir         string    `json:"work_dir,omitempty"`
	Mode            string    `json:"mode"`
	RunID           string    `json:"run_id"`
	ParentPID       int       `json:"parent_pid"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type upgradeReady struct {
	RunID   string `json:"run_id"`
	Version string `json:"version"`
	PID     int    `json:"pid"`
}

type UpgradeProbe struct {
	Product  string `json:"product"`
	Version  string `json:"version"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Protocol int    `json:"protocol"`
}

func CurrentUpgradeProbe() UpgradeProbe {
	return UpgradeProbe{Product: "jarpilot-server", Version: version.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Protocol: 1}
}

type UpgradeInfo struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
	Mode      string `json:"mode"`
	Busy      bool   `json:"busy"`
}

type ServerUpdater struct {
	mu       sync.Mutex
	busy     bool
	dataDir  string
	exe      string
	mode     string
	reason   string
	shutdown func()
	validate func(string) (string, error)
	spawn    func(string, *UpgradePlan) error
	schedule func(func())
}

func NewServerUpdater(dataDir string, shutdown func()) *ServerUpdater {
	u := &ServerUpdater{mode: "foreground", shutdown: shutdown, validate: validateServerBinary, spawn: SpawnUpgradeHelper,
		schedule: func(f func()) { time.AfterFunc(2*time.Second, f) }}
	if !service.Interactive() && os.Getenv("JARPILOT_LAUNCH_MODE") != "foreground" {
		u.mode = "service"
	}
	var err error
	u.dataDir, err = filepath.Abs(dataDir)
	if err != nil {
		u.reason = err.Error()
		return u
	}
	u.exe, err = os.Executable()
	if err == nil {
		u.exe, err = filepath.EvalSymlinks(u.exe)
	}
	if err != nil {
		u.reason = err.Error()
		return u
	}
	for _, part := range strings.Split(filepath.ToSlash(u.exe), "/") {
		if strings.HasPrefix(part, "go-build") {
			u.reason = "go run 临时程序不支持在线升级，请先运行构建好的控制端二进制"
			return u
		}
	}
	if supported, reason := upgradeModeSupport(u.mode); !supported {
		u.reason = reason
	}
	return u
}

func (u *ServerUpdater) planPath() string { return filepath.Join(u.dataDir, "server-upgrade.json") }

func activeUpgrade(state string) bool {
	return state == "preparing" || state == "restarting" || state == "rolling_back"
}

func (u *ServerUpdater) Status() UpgradePlan {
	if u == nil {
		return UpgradePlan{State: "idle"}
	}
	p, err := loadUpgradePlan(u.planPath())
	if os.IsNotExist(err) {
		return UpgradePlan{State: "idle"}
	}
	if err != nil {
		return UpgradePlan{State: "unknown", Message: "暂时无法读取升级状态: " + err.Error()}
	}
	return *p
}

func (u *ServerUpdater) Info() UpgradeInfo {
	if u == nil {
		return UpgradeInfo{Reason: "当前运行方式不支持在线升级"}
	}
	u.mu.Lock()
	busy := u.busy
	u.mu.Unlock()
	return UpgradeInfo{Supported: u.reason == "", Reason: u.reason, Mode: u.mode, Busy: busy || activeUpgrade(u.Status().State)}
}

func (u *ServerUpdater) begin() error {
	if u == nil {
		return fmt.Errorf("当前控制端不支持在线升级")
	}
	if u.reason != "" {
		return fmt.Errorf("%s", u.reason)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	p, err := loadUpgradePlan(u.planPath())
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("无法读取已有升级计划，请检查状态文件: %w", err)
	}
	if u.busy || p != nil && activeUpgrade(p.State) {
		return errUpgradeBusy
	}
	u.busy = true
	return nil
}

func (u *ServerUpdater) release() { u.mu.Lock(); u.busy = false; u.mu.Unlock() }

func (u *ServerUpdater) prepare(src, wantSHA string, size int64, requester ...string) (_ *UpgradePlan, err error) {
	workDir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("无法确认控制端工作目录: %w", err)
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(random[:])
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	p := &UpgradePlan{ID: id, State: "preparing", Message: "文件已验证，准备重启控制端", PreviousVersion: version.Version,
		Target: u.exe, Staged: u.exe + ".new-" + id + suffix, Backup: u.exe + ".old-" + id,
		Helper: u.exe + ".upgrade-helper-" + id + suffix, DataDir: u.dataDir, WorkDir: workDir, Mode: u.mode, ParentPID: os.Getpid(), SHA256: wantSHA}
	if len(requester) > 0 {
		p.RequestedBy = requester[0]
	}
	accepted := false
	defer func() {
		if !accepted {
			_ = os.Remove(p.Staged)
			_ = os.Remove(p.Helper)
		}
	}()
	if err := copyUpgradeFile(src, p.Staged, wantSHA, size); err != nil {
		if upgradebackup.FileInfected(err) {
			return nil, errors.New(infectedFile("上传的新程序"))
		}
		return nil, fmt.Errorf("暂存新控制端失败: %w", err)
	}
	p.NewVersion, err = u.validate(p.Staged)
	if err != nil {
		return nil, err
	}
	if err := copyUpgradeFile(u.exe, p.Helper, "", -1); err != nil {
		return nil, fmt.Errorf("准备升级辅助程序失败: %w", err)
	}
	if err := saveUpgradePlan(u.planPath(), p); err != nil {
		return nil, err
	}
	if err := u.spawn(u.planPath(), p); err != nil {
		p.State, p.Message = "failed", "启动升级辅助程序失败: "+err.Error()
		_ = saveUpgradePlan(u.planPath(), p)
		return nil, fmt.Errorf("%s", p.Message)
	}
	accepted = true
	return p, nil
}

// commit is called only after the upload response was written. The foreground
// process shuts down itself; a service helper requests a normal service stop.
func (u *ServerUpdater) commit(p *UpgradePlan) {
	u.schedule(func() {
		if err := atomicUpgradeFile(u.planPath()+".commit", []byte(p.ID)); err != nil {
			p.State, p.Message = "failed", "提交升级失败，当前程序继续运行: "+err.Error()
			_ = saveUpgradePlan(u.planPath(), p)
			return
		}
		if p.Mode == "foreground" && u.shutdown != nil {
			u.shutdown()
		}
	})
}

// MarkReady runs after successful HTTP/TLS binding, not during config parsing.
func (u *ServerUpdater) MarkReady() error {
	if u == nil {
		return nil
	}
	p, err := loadUpgradePlan(u.planPath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if (p.State != "restarting" && p.State != "rolling_back") || p.Target != u.exe || p.RunID == "" {
		return nil
	}
	data, err := json.Marshal(upgradeReady{RunID: p.RunID, Version: version.Version, PID: os.Getpid()})
	if err != nil {
		return err
	}
	return atomicUpgradeFile(u.planPath()+".ready", data)
}

func copyUpgradeFile(src, dst, wantSHA string, wantSize int64) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("升级文件必须是普通文件")
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		out.Close()
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, hash), in)
	if err != nil {
		return err
	}
	if wantSize >= 0 && n != wantSize {
		return fmt.Errorf("升级文件大小不一致")
	}
	if wantSHA != "" && hex.EncodeToString(hash.Sum(nil)) != wantSHA {
		return fmt.Errorf("升级文件 SHA256 校验失败")
	}
	if err := out.Chmod(0o755); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return out.Close()
}

// Identify the program and target platform before executing its version probe.
func validateServerBinary(path string) (string, error) {
	// Antivirus and endpoint security often hold or block a program that was
	// just written; wait for them as the replacement step does.
	deadline := time.Now().Add(upgradeFileWait)
	if err := waitReadable(path, upgradeFileWait); err != nil {
		return "", errors.New(unreadableProgram(err))
	}
	if problem := serverProgramProblem(path, runtime.GOOS, runtime.GOARCH, "本控制端"); problem != "" {
		return "", errors.New(problem)
	}
	var version string
	err := upgradebackup.RetryBusy(time.Until(deadline), func() (err error) {
		version, err = runUpgradeProbe(path, "--version")
		return err
	})
	if err != nil {
		if upgradebackup.FileInfected(err) {
			return "", errors.New(infectedFile("上传的新程序"))
		}
		if upgradebackup.FileBusy(err) {
			return "", fmt.Errorf("新程序无法运行（--version）: %w；%s", err, antivirusHint)
		}
		return "", fmt.Errorf("新程序无法运行（--version）: %w", err)
	}
	version = strings.TrimSpace(version)
	if !strings.HasPrefix(version, "jarpilot-server version ") {
		return "", fmt.Errorf("新程序身份校验失败")
	}
	version = strings.TrimPrefix(version, "jarpilot-server version ")
	if version == "" || len(version) > 128 || strings.ContainsAny(version, "\r\n\t ") {
		return "", fmt.Errorf("新程序版本无效")
	}
	probeJSON, err := runUpgradeProbe(path, "_upgrade-probe")
	if err != nil {
		return "", fmt.Errorf("新程序不支持在线升级协议，请选择 0.20.0 或更新的控制端构建: %w", err)
	}
	var probe UpgradeProbe
	if json.Unmarshal([]byte(probeJSON), &probe) != nil || probe != (UpgradeProbe{Product: "jarpilot-server", Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH, Protocol: 1}) {
		return "", fmt.Errorf("新程序升级协议校验失败")
	}
	return version, nil
}

type probeOutput struct{ data []byte }

func (w *probeOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 4096 - len(w.data); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		w.data = append(w.data, p...)
	}
	return n, nil
}

func runUpgradeProbe(exe string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	var output probeOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	return string(output.data), err
}

func loadUpgradePlan(path string) (*UpgradePlan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p UpgradePlan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func saveUpgradePlan(path string, p *UpgradePlan) error {
	p.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return atomicUpgradeFile(path, data)
}

func atomicUpgradeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".upgrade-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Windows readers can briefly prevent replacement while polling status.
	for attempt := 0; ; attempt++ {
		err := os.Rename(f.Name(), path)
		if err == nil || runtime.GOOS != "windows" || attempt >= 9 {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
