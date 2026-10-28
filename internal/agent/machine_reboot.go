package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"jarpilot/internal/securefile"
)

const machineRebootDelay = time.Minute

type MachineRebootStatus struct {
	Scheduled        bool   `json:"scheduled"`
	RebootAt         string `json:"reboot_at,omitempty"`
	SecondsRemaining int64  `json:"seconds_remaining"`
}

type persistedMachineReboot struct {
	RebootAt time.Time `json:"reboot_at"`
}

func (c *Connector) machineRebootPath() string {
	return filepath.Join(c.paths.Base, "machine_reboot.json")
}

func (c *Connector) machineRebootStatus() MachineRebootStatus {
	c.rebootMu.Lock()
	defer c.rebootMu.Unlock()
	return c.machineRebootStatusLocked()
}

func (c *Connector) machineRebootStatusLocked() MachineRebootStatus {
	if c.rebootAt.IsZero() {
		return MachineRebootStatus{}
	}
	remaining := time.Until(c.rebootAt)
	seconds := int64(remaining / time.Second)
	if remaining > time.Duration(seconds)*time.Second {
		seconds++
	}
	if seconds < 0 {
		seconds = 0
	}
	return MachineRebootStatus{Scheduled: true, RebootAt: c.rebootAt.Format(time.RFC3339), SecondsRemaining: seconds}
}

// The countdown belongs to this Agent, so cancelling it cannot affect an
// unrelated shutdown scheduled by an operator or another application.
func (c *Connector) scheduleMachineReboot() (MachineRebootStatus, error) {
	c.rebootMu.Lock()
	defer c.rebootMu.Unlock()
	if !c.rebootAt.IsZero() && time.Until(c.rebootAt) > 0 {
		return c.machineRebootStatusLocked(), nil
	}
	at := time.Now().Add(machineRebootDelay)
	data, _ := json.Marshal(persistedMachineReboot{RebootAt: at})
	if err := securefile.WriteFile(c.machineRebootPath(), data); err != nil {
		return MachineRebootStatus{}, err
	}
	if c.rebootTimer != nil {
		c.rebootTimer.Stop()
	}
	c.rebootAt = at
	c.rebootTimer = time.AfterFunc(time.Until(at), c.fireMachineReboot)
	return c.machineRebootStatusLocked(), nil
}

func (c *Connector) cancelMachineReboot() (MachineRebootStatus, error) {
	c.rebootMu.Lock()
	defer c.rebootMu.Unlock()
	if c.rebootAt.IsZero() {
		return MachineRebootStatus{}, fmt.Errorf("没有可取消的机器重启计划")
	}
	if err := os.Remove(c.machineRebootPath()); err != nil && !os.IsNotExist(err) {
		return MachineRebootStatus{}, err
	}
	if c.rebootTimer != nil {
		c.rebootTimer.Stop()
	}
	c.rebootTimer = nil
	c.rebootAt = time.Time{}
	return MachineRebootStatus{}, nil
}

func (c *Connector) pauseMachineReboot() {
	c.rebootMu.Lock()
	if c.rebootTimer != nil {
		c.rebootTimer.Stop()
		c.rebootTimer = nil
	}
	c.rebootMu.Unlock()
}

func (c *Connector) restoreMachineReboot() {
	data, err := securefile.ReadFile(c.machineRebootPath())
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		log.Printf("读取机器重启计划失败: %v", err)
		return
	}
	var state persistedMachineReboot
	if err := json.Unmarshal(data, &state); err != nil || state.RebootAt.IsZero() {
		log.Printf("机器重启计划文件无效，未安排重启")
		return
	}
	if !state.RebootAt.After(time.Now()) {
		_ = os.Remove(c.machineRebootPath())
		return
	}
	c.rebootMu.Lock()
	c.rebootAt = state.RebootAt
	c.rebootTimer = time.AfterFunc(time.Until(state.RebootAt), c.fireMachineReboot)
	c.rebootMu.Unlock()
	log.Printf("已恢复机器重启计划: %s", state.RebootAt.Format(time.RFC3339))
}

func (c *Connector) fireMachineReboot() {
	c.rebootMu.Lock()
	if c.rebootAt.IsZero() {
		c.rebootMu.Unlock()
		return
	}
	c.rebootAt = time.Time{}
	if c.rebootTimer != nil {
		c.rebootTimer.Stop()
	}
	c.rebootTimer = nil
	if err := os.Remove(c.machineRebootPath()); err != nil && !os.IsNotExist(err) {
		log.Printf("清理机器重启计划失败: %v", err)
	}
	c.rebootMu.Unlock()
	run := c.rebootExec
	if run == nil {
		run = executeMachineReboot
	}
	if err := run(); err != nil {
		log.Printf("执行机器重启失败: %v", err)
	}
}

func executeMachineReboot() error {
	name, args, err := machineRebootCommand(runtime.GOOS)
	if err != nil {
		return err
	}
	path, err := resolveRebootCommand(name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if len(message) > 512 {
			message = message[:512]
		}
		return fmt.Errorf("安排机器重启失败: %w: %s", err, message)
	}
	return nil
}

func machineRebootCommand(goos string) (string, []string, error) {
	switch goos {
	case "windows":
		return "shutdown.exe", []string{"/r", "/t", "0", "/c", "JarPilot planned reboot"}, nil
	case "linux", "darwin":
		return "shutdown", []string{"-r", "now"}, nil
	default:
		return "", nil, fmt.Errorf("暂不支持在 %s 上重启机器", goos)
	}
}

func resolveRebootCommand(name string) (string, error) {
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		if root != "" {
			path := filepath.Join(root, "System32", name)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
		}
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		for _, dir := range []string{"/usr/sbin", "/sbin", "/usr/bin", "/bin"} {
			path := filepath.Join(dir, name)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("未找到系统重启命令 %s: %w", name, err)
	}
	return path, nil
}
