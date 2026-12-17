package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"jarpilot/internal/securefile"
)

// The reverse proxy runs on its own, outside the supervisor: it keeps serving
// while the Agent restarts or is upgraded. With auto_restart in its settings,
// the Agent looks every few seconds whether it still runs and starts it again
// when it ended by itself or with the machine. A proxy stopped on the page
// stays stopped until it is started there again.

// nginxWatchInterval is how often the Agent looks. The first look is one
// interval after the Agent starts, which leaves a proxy that the system
// starts at boot time to come up by itself.
var nginxWatchInterval = 5 * time.Second

const (
	nginxWatchBackoffBase = 5 // seconds; doubles up to maxBackoff
	nginxWatchErrorLimit  = 500
	// nginxComesUpWait is how long nginx gets to write its pid file after its
	// launcher exited.
	nginxComesUpWait = 500 * time.Millisecond
)

// nginxWatchState: armed and manualStop outlast the Agent, the rest does not.
type nginxWatchState struct {
	armed      bool // it was started, so it should be running
	manualStop bool // it was stopped on the page
	restarts   int
	failures   int
	lastError  string
	nextRetry  time.Time
	child      *nginxChild
}

type nginxWatchFile struct {
	Armed      bool `json:"armed"`
	ManualStop bool `json:"manual_stop"`
}

// nginxChild is a proxy this Agent started that stayed in the foreground:
// Crest, or nginx on Windows.
type nginxChild struct {
	command string
	pid     int
	gone    chan struct{} // closed when it ended
}

func (c *Connector) nginxWatchPath() string {
	return filepath.Join(c.paths.Base, "nginx_watch.json")
}

func (c *Connector) loadNginxWatch() {
	data, err := os.ReadFile(c.nginxWatchPath())
	if os.IsNotExist(err) {
		return
	}
	var saved nginxWatchFile
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil {
		log.Printf("读取反向代理自动拉起状态失败，启动反向代理后重新进入守护: %v", err)
		return
	}
	c.nginxWatchMu.Lock()
	defer c.nginxWatchMu.Unlock()
	c.nginxWatch.armed, c.nginxWatch.manualStop = saved.Armed, saved.ManualStop
}

// saveNginxWatchLocked is called with nginxWatchMu held.
func (c *Connector) saveNginxWatchLocked() {
	data, err := json.Marshal(nginxWatchFile{Armed: c.nginxWatch.armed, ManualStop: c.nginxWatch.manualStop})
	if err == nil {
		err = securefile.WriteFile(c.nginxWatchPath(), append(data, '\n'))
	}
	if err != nil {
		log.Printf("保存反向代理自动拉起状态失败: %v", err)
	}
}

// setNginxWatch records what the user asked for, and forgets earlier failures.
func (c *Connector) setNginxWatch(armed, manualStop bool) {
	c.nginxWatchMu.Lock()
	defer c.nginxWatchMu.Unlock()
	c.nginxWatch.armed, c.nginxWatch.manualStop = armed, manualStop
	c.nginxWatch.clearFailures()
	c.saveNginxWatchLocked()
}

func (s *nginxWatchState) clearFailures() {
	s.failures, s.lastError, s.nextRetry = 0, "", time.Time{}
}

// nginxForeground returns the process this Agent started with these settings
// if it stayed in the foreground and has not ended, otherwise nil.
func (c *Connector) nginxForeground(ng NginxConfig) *nginxChild {
	args, _, err := nginxStartArgs(ng)
	if err != nil {
		return nil
	}
	c.nginxWatchMu.Lock()
	defer c.nginxWatchMu.Unlock()
	child := c.nginxWatch.child
	if child == nil || child.command != ng.Bin+" "+strings.Join(args, " ") {
		return nil
	}
	select {
	case <-child.gone:
		return nil
	default:
		return child
	}
}

// nginxWatchSettingsSaved applies saved settings to the watch. Switching it
// off leaves the proxy running. Switching it on takes over a proxy that runs,
// seen or only known to run; one that does not waits to be started. Saved
// again while on, a proxy stopped on the page stays stopped, even if it still
// runs: it may be ending. One that is down is left as it was, except that a
// different program has not been started yet and waits for that.
func (c *Connector) nginxWatchSettingsSaved(before, ng NginxConfig) {
	if !ng.AutoRestart {
		c.setNginxWatch(false, false)
		return
	}
	sameWatched := before.AutoRestart && before.Type == ng.Type && sameFilePath(before.Bin, ng.Bin)
	if sameWatched {
		c.nginxWatchMu.Lock()
		manualStop := c.nginxWatch.manualStop
		c.nginxWatchMu.Unlock()
		if manualStop {
			return
		}
	}
	if running, _, _ := c.nginxProc(ng, validateNginxBinary(ng.Bin) == nil); running || c.nginxForeground(ng) != nil {
		c.setNginxWatch(true, false)
		return
	}
	if !sameWatched {
		c.setNginxWatch(false, false)
	}
}

// addNginxWatch adds the watch's state to the proxy's status.
func (c *Connector) addNginxWatch(out map[string]any) {
	c.nginxWatchMu.Lock()
	defer c.nginxWatchMu.Unlock()
	s := &c.nginxWatch
	retryIn := int64(0)
	if wait := time.Until(s.nextRetry); !s.nextRetry.IsZero() && wait > 0 {
		retryIn = int64((wait + time.Second - 1) / time.Second)
	}
	out["watch_armed"] = s.armed
	out["watch_manual_stop"] = s.manualStop
	out["watch_restarts"] = s.restarts
	out["watch_failures"] = s.failures
	out["watch_last_error"] = s.lastError
	out["watch_retry_in_sec"] = retryIn
}

// RunNginxWatch runs until stop closes or the Connector stops. It never stops
// the proxy: that outlives the Agent.
func (c *Connector) RunNginxWatch(stop <-chan struct{}) {
	ticker := time.NewTicker(nginxWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.nginxWatchStep()
		}
	}
}

// nginxWatchTarget returns the proxy to look after, if there is one now and
// its files are in place.
func (c *Connector) nginxWatchTarget() (NginxConfig, bool) {
	if c.mgr != nil && c.mgr.UpgradeInProgress() {
		return NginxConfig{}, false
	}
	cur := c.nginxCfg()
	if cur == nil || !cur.AutoRestart {
		return NginxConfig{}, false
	}
	ng := cur.Resolved()
	if ng.ConfDir == "" || validateNginxBinary(ng.Bin) != nil {
		return NginxConfig{}, false
	}
	if ng.ConfFile != "" {
		if _, err := os.Stat(ng.ConfFile); err != nil {
			return NginxConfig{}, false
		}
	}
	return ng, true
}

func (c *Connector) nginxWatchStep() {
	if _, ok := c.nginxWatchTarget(); !ok {
		return
	}
	c.nginxOpMu.Lock()
	defer c.nginxOpMu.Unlock()
	// What held the lock may have changed all of it.
	ng, ok := c.nginxWatchTarget()
	if !ok {
		return
	}
	running, _, _ := c.nginxProc(ng, true)
	if !c.nginxWatchShouldStart(running) {
		return
	}
	err := c.nginxRevive(ng)

	c.nginxWatchMu.Lock()
	defer c.nginxWatchMu.Unlock()
	s := &c.nginxWatch
	if err == nil {
		s.restarts++
		s.clearFailures()
		log.Printf("反向代理进程未运行，已自动拉起（累计 %d 次）", s.restarts)
		return
	}
	s.failures++
	s.lastError = nginxWatchError(err)
	delay := backoffDelay(nginxWatchBackoffBase, s.failures)
	s.nextRetry = time.Now().Add(delay)
	log.Printf("反向代理自动拉起失败（连续第 %d 次），%s 后重试: %s", s.failures, delay, s.lastError)
}

// nginxWatchShouldStart takes note of what was seen and tells whether the
// proxy is to be started now.
func (c *Connector) nginxWatchShouldStart(running bool) bool {
	c.nginxWatchMu.Lock()
	defer c.nginxWatchMu.Unlock()
	s := &c.nginxWatch
	if !running {
		return s.armed && !s.manualStop && !time.Now().Before(s.nextRetry)
	}
	if !s.armed && !s.manualStop {
		s.armed = true
		c.saveNginxWatchLocked()
	}
	s.clearFailures()
	return false
}

// nginxRevive starts the proxy again. Called with nginxOpMu held.
func (c *Connector) nginxRevive(ng NginxConfig) error {
	// nginx with its pid file somewhere else, or a Crest that does not answer,
	// looks as if it did not run. nginx on Windows starts any number of times
	// on the same port, so never start a second beside one known to run.
	if child := c.nginxForeground(ng); child != nil {
		where := "crest -s status 没有响应"
		if ng.Type != "crest" {
			where = "在 logs/nginx.pid 里读不到它，请检查配置里的 pid 路径"
		}
		return fmt.Errorf("程序（PID %d）还在运行，但检测不到运行状态（%s），没有重复启动", child.pid, where)
	}
	_, _ = ensureNginxRuntimeDirs(ng)
	out, err := c.nginxStart(ng)
	if err != nil {
		return err
	}
	if out["ok"] != true {
		if text, _ := out["output"].(string); text != "" {
			return errors.New(text)
		}
		text, _ := out["error"].(string)
		return errors.New(text)
	}
	if !c.nginxComesUp(ng) {
		return errors.New("启动命令已执行，但没有检测到运行中的进程；请查看反向代理日志，nginx 还要检查配置里的 pid 路径")
	}
	return nil
}

// nginxComesUp tells, after a start that did not fail, whether the proxy
// runs. One that went to the background gets a moment to be seen: nginx's
// launcher exits before its master writes the pid file.
func (c *Connector) nginxComesUp(ng NginxConfig) bool {
	if c.nginxForeground(ng) != nil {
		return true
	}
	for deadline := time.Now().Add(nginxComesUpWait); ; time.Sleep(50 * time.Millisecond) {
		if running, _, _ := c.nginxProc(ng, true); running {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// Crest prints its management address with the token in it; the status anyone
// with the proxy menu can read must not repeat it.
var urlTokenRe = regexp.MustCompile(`(?i)([?&]token=)[^\s&"'<>]+`)

func nginxWatchError(err error) string {
	text := []rune(urlTokenRe.ReplaceAllString(err.Error(), "${1}***"))
	if len(text) > nginxWatchErrorLimit {
		text = text[:nginxWatchErrorLimit]
	}
	return string(text)
}
