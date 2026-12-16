package agent

import (
	"context"
	"crypto/rand"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/upgradebackup"
)

const (
	// How long a scanner may keep the new program open before the swap starts.
	agentUpgradeReleaseTimeout = time.Minute
	// How long each rename of the swap is retried while the file is held.
	agentUpgradeRenameTimeout = 30 * time.Second
)

// agentUpgradeBusy explains a rename that failed because another process,
// usually antivirus, still held the program.
func agentUpgradeBusy(err error) error {
	if upgradebackup.FileBusy(err) {
		return fmt.Errorf("%w（程序文件被其他进程占用，多为杀毒或安全软件正在扫描；请稍后重试，或把 Agent 目录加入其信任区）", err)
	}
	return err
}

// agentProgramInfected explains a new Agent program that antivirus judged a
// virus or potentially unwanted software and will not let be read or run.
const agentProgramInfected = "新 Agent 程序已完整收到，但这台机器的杀毒软件（Windows 上通常是 Microsoft Defender）把它判定为病毒或潜在不需要的软件并拦截了，可能已隔离；没有做任何替换，业务不受影响。" +
	"确认程序可信后再放行：可以用发布附件里的 SHA256SUMS 核对，没有数字签名的程序容易被误报。然后在这台机器的“Windows 安全中心 → 病毒和威胁防护 → 保护历史记录”里找到这条记录，选择“允许在设备上”，" +
	"并在“病毒和威胁防护设置 → 排除项”里加入 Agent 的程序所在目录和数据目录，再重试；用其他杀毒软件时，在它的隔离区和信任区里做同样的处理。"

// AgentUpdate hands off supervision without stopping business processes. A
// compatible new Agent resumes the identity-checked process records on startup.
func (c *Connector) AgentUpdate(p proto.PutFilePayload, downloaders ...fileDownloader) (map[string]any, error) {
	if !c.upgradeMu.TryLock() {
		return nil, fmt.Errorf("Agent 升级正在进行中")
	}
	defer c.upgradeMu.Unlock()
	if c.mgr.UpgradeInProgress() {
		return nil, fmt.Errorf("Agent 已在交接进程，请等待重新上线")
	}
	if c.sysPkgInstalling() {
		return nil, fmt.Errorf("当前正在安装系统包，请等待安装完成后再升级 Agent")
	}
	if err := c.mgr.BeginUpgradePending(); err != nil {
		return nil, err
	}
	defer c.mgr.EndUpgradePending()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return nil, err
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
	newPath := exe + ".new-" + id + suffix
	helper := exe + ".upgrade-helper-" + id + suffix
	accepted := false
	defer func() {
		if !accepted {
			_ = os.Remove(newPath)
			_ = os.Remove(helper)
		}
	}()
	if p.Format != "" && p.Format != "zip" && p.Format != "tgz" && p.Format != "gzip" {
		return nil, fmt.Errorf("不支持的 Agent 升级格式")
	}
	downloadPath := newPath
	if p.Format != "" {
		downloadPath = newPath + ".archive"
		defer os.Remove(downloadPath)
	}
	var downloadErr error
	if p.TransferID == "" {
		downloadErr = c.downloadFileWithTimeout(p.FileID, downloadPath, p.SHA256, proto.FileTransferTimeout(p.Size), p.DownloadBaseURL)
	} else {
		downloadErr = c.downloadPayload(p.FileID, downloadPath, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...)
	}
	if downloadErr != nil {
		_ = os.Remove(newPath)
		return nil, downloadErr
	}
	if p.Format != "" {
		expected := "jarpilot-agent" + suffix
		if err := extractAgentUpgrade(downloadPath, newPath, p.Format, expected); err != nil {
			if upgradebackup.FileInfected(err) {
				return nil, errors.New(agentProgramInfected)
			}
			return nil, fmt.Errorf("解压 Agent 升级包失败: %w", err)
		}
	}
	if err := os.Chmod(newPath, 0o755); err != nil {
		_ = os.Remove(newPath)
		return nil, err
	}

	newVer, err := validateAgentUpgrade(newPath)
	if err != nil {
		return nil, err
	}
	if err := prepareAgentPreserveRuntime(); err != nil {
		return nil, err
	}
	if err := copyFile(exe, helper); err != nil {
		return nil, err
	}
	if err := os.Chmod(helper, 0o755); err != nil {
		return nil, err
	}
	// A scanner still reading the new program would make the swap below fail
	// after supervision has been handed over; wait while nothing is changed.
	if err := upgradebackup.WaitReleased(agentUpgradeReleaseTimeout, newPath); err != nil {
		return nil, fmt.Errorf("新程序一直被占用，未做任何替换，业务不受影响: %w", agentUpgradeBusy(err))
	}
	if err := c.mgr.PrepareUpgrade(); err != nil {
		if restoreErr := c.mgr.AbortUpgrade(); restoreErr != nil {
			return nil, fmt.Errorf("准备交接失败: %v；恢复监管失败（业务进程未停止）: %w", err, restoreErr)
		}
		return nil, err
	}
	abort := func(cause error) (map[string]any, error) {
		if err := c.mgr.AbortUpgrade(); err != nil {
			return nil, fmt.Errorf("%v；恢复监管失败（业务进程未停止）: %w", cause, err)
		}
		return nil, cause
	}
	oldPath := exe + ".old-" + id
	if err := upgradebackup.Rename(exe, oldPath, agentUpgradeRenameTimeout); err != nil {
		return abort(fmt.Errorf("备份当前程序失败: %w", agentUpgradeBusy(err)))
	}
	// Retention orders backups by upgrade time, not by the binary build time.
	now := time.Now()
	_ = os.Chtimes(oldPath, now, now)
	if err := upgradebackup.Rename(newPath, exe, agentUpgradeRenameTimeout); err != nil {
		if restoreErr := upgradebackup.Rename(oldPath, exe, agentUpgradeRenameTimeout); restoreErr != nil {
			return abort(fmt.Errorf("替换失败: %v；程序备份在 %s，恢复失败: %w", err, oldPath, restoreErr))
		}
		return abort(fmt.Errorf("替换程序失败（旧程序已恢复）: %w", agentUpgradeBusy(err)))
	}

	if err := spawnAgentUpgradeHelper(helper, exe, c.paths.Base, os.Getpid(), agentUpgradeMode()); err != nil {
		if moveErr := upgradebackup.Rename(exe, newPath, agentUpgradeRenameTimeout); moveErr != nil {
			return abort(fmt.Errorf("启动辅助程序失败: %v；保留程序备份 %s，移开新程序失败: %w", err, oldPath, moveErr))
		}
		if restoreErr := upgradebackup.Rename(oldPath, exe, agentUpgradeRenameTimeout); restoreErr != nil {
			return abort(fmt.Errorf("辅助程序失败: %v；恢复程序失败: %w，备份: %s", err, restoreErr, oldPath))
		}
		return abort(fmt.Errorf("启动升级辅助程序失败，旧程序和监管已恢复: %w", err))
	}

	accepted = true
	log.Printf("agent 升级就绪（%s），业务进程保持运行，2 秒后交由新 Agent 接管", newVer)
	time.AfterFunc(2*time.Second, func() {
		// The next version might not know how to clean up after this one.
		c.stopResourceTune(resourceTuneUpgradeTimeout)
		log.Printf("agent 退出以完成升级")
		os.Exit(0)
	})
	return map[string]any{"result": "updating", "new_version": newVer, "services_preserved": true}, nil
}

type AgentUpgradeProbe struct {
	Product string `json:"product"`
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Handoff int    `json:"handoff"`
}

func CurrentAgentUpgradeProbe() AgentUpgradeProbe {
	return AgentUpgradeProbe{Product: "jarpilot-agent", Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Handoff: 1}
}

func validateAgentUpgrade(path string) (string, error) {
	info, err := buildinfo.ReadFile(path)
	if upgradebackup.FileInfected(err) {
		return "", errors.New(agentProgramInfected)
	}
	if err != nil || info.Path != "jarpilot/cmd/jarpilot-agent" {
		return "", fmt.Errorf("请选择正确的 Agent 二进制文件")
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		return "", fmt.Errorf("Agent 二进制平台与当前机器不匹配")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "_agent-upgrade-probe")
	var out limitedAgentUpgradeOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if upgradebackup.FileInfected(err) {
			return "", errors.New(agentProgramInfected)
		}
		return "", fmt.Errorf("新 Agent 不支持保留业务进程的升级协议（需要 0.21.0 或更新版本）: %w", err)
	}
	var p AgentUpgradeProbe
	if json.Unmarshal(out.data, &p) != nil || p.Product != "jarpilot-agent" || p.Handoff != 1 || p.OS != runtime.GOOS || p.Arch != runtime.GOARCH || p.Version == "" || strings.ContainsAny(p.Version, "\r\n\t ") || len(p.Version) > 128 {
		return "", fmt.Errorf("Agent 交接协议校验失败")
	}
	return p.Version, nil
}

type limitedAgentUpgradeOutput struct{ data []byte }

func (w *limitedAgentUpgradeOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 4096 - len(w.data); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		w.data = append(w.data, p...)
	}
	return n, nil
}
