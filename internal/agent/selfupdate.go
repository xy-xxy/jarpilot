package agent

import (
	"context"
	"crypto/rand"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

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
	if err := os.Rename(exe, oldPath); err != nil {
		return abort(fmt.Errorf("备份当前程序失败: %w", err))
	}
	// Retention orders backups by upgrade time, not by the binary build time.
	now := time.Now()
	_ = os.Chtimes(oldPath, now, now)
	if err := os.Rename(newPath, exe); err != nil {
		if restoreErr := os.Rename(oldPath, exe); restoreErr != nil {
			return abort(fmt.Errorf("替换失败: %v；程序备份在 %s，恢复失败: %w", err, oldPath, restoreErr))
		}
		return abort(fmt.Errorf("替换程序失败（旧程序已恢复）: %w", err))
	}

	if err := spawnAgentUpgradeHelper(helper, exe, c.paths.Base, os.Getpid(), agentUpgradeMode()); err != nil {
		if moveErr := os.Rename(exe, newPath); moveErr != nil {
			return abort(fmt.Errorf("启动辅助程序失败: %v；保留程序备份 %s，移开新程序失败: %w", err, oldPath, moveErr))
		}
		if restoreErr := os.Rename(oldPath, exe); restoreErr != nil {
			return abort(fmt.Errorf("辅助程序失败: %v；恢复程序失败: %w，备份: %s", err, restoreErr, oldPath))
		}
		return abort(fmt.Errorf("启动升级辅助程序失败，旧程序和监管已恢复: %w", err))
	}

	accepted = true
	log.Printf("agent 升级就绪（%s），业务进程保持运行，2 秒后交由新 Agent 接管", newVer)
	time.AfterFunc(2*time.Second, func() {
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
