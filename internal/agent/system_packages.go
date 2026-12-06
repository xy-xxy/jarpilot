package agent

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
	"jarpilot/internal/sysinfo"
)

const (
	sysPkgStatePreflightReady = "preflight_ready"
	sysPkgStateInstalling     = "installing"
	sysPkgStateSucceeded      = "succeeded"
	sysPkgStateFailed         = "failed"

	sysPkgDefaultPreflightTTL   = 30 * time.Minute
	sysPkgDefaultInstallTimeout = 30 * time.Minute
	sysPkgPreflightCmdTimeout   = 5 * time.Minute
	sysPkgQueryCmdTimeout       = 2 * time.Minute
	sysPkgDefaultStreamMaxBytes = 512 << 10
	sysPkgOutputChunkMaxBytes   = 128 << 10
	sysPkgOutputWaitMax         = 25 * time.Second
	sysPkgMaxExecutables        = 50
)

// Overridable in tests.
var (
	sysPkgArchiveEntryLimit  = 2000
	sysPkgArchiveTotalLimit  = int64(4 << 30)
	sysPkgArchiveSingleLimit = int64(2 << 30)
)

var (
	validSysPkgNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,254}$`)
	aptSimUpgradeRe   = regexp.MustCompile(`^Inst\s+([^\s\[]+)\s+\[([^\]]+)\]\s+\(([^\s\)]+)`)
)

type sysPkgCmdResult struct {
	Output   string
	ExitCode int
}

type sysPkgHost struct {
	goos        string
	goarch      string
	machineArch string
	geteuid     func() int
	identity    func() sysinfo.SystemIdentity
	lookPath    func(string) (string, error)
	runCmd      func(ctx context.Context, dir string, env []string, name string, args ...string) (sysPkgCmdResult, error)
	streamCmd   func(ctx context.Context, dir string, env []string, out io.Writer, name string, args ...string) (int, error)
	statFile    func(path string) (os.FileInfo, error)
	hostGuard   func() string
	now         func() time.Time
}

type stagedSysPkg struct {
	Index    int
	OrigFile string
	SafeFile string
	Name     string
	Version  string
	Arch     string
}

type persistedSysPkgState struct {
	Batch    proto.SystemPkgBatchView `json:"batch"`
	ExitCode int                      `json:"exit_code"`
}

type sysPkgBatch struct {
	view            proto.SystemPkgBatchView
	dir             string
	pkgs            []stagedSysPkg
	beforeInstalled map[string]string
	expiresAt       time.Time
	expireTimer     *time.Timer
	stream          *sysPkgStream
	exitCode        int
}

type sysPkgStream struct {
	mu          sync.Mutex
	cond        *sync.Cond
	maxBytes    int
	buf         []byte
	startOffset int64
	done        bool
	exitCode    int
	errMsg      string
}

func newSysPkgStream(maxBytes int) *sysPkgStream {
	if maxBytes <= 0 {
		maxBytes = sysPkgDefaultStreamMaxBytes
	}
	s := &sysPkgStream{maxBytes: maxBytes}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *sysPkgStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	if len(s.buf) > s.maxBytes {
		drop := len(s.buf) - s.maxBytes
		if nl := bytes.IndexByte(s.buf[drop:], '\n'); nl >= 0 && nl < 4096 && drop+nl+1 < len(s.buf) {
			drop += nl + 1
		}
		s.buf = append([]byte(nil), s.buf[drop:]...)
		s.startOffset += int64(drop)
	}
	s.cond.Broadcast()
	return len(p), nil
}

func (s *sysPkgStream) totalOffset() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startOffset + int64(len(s.buf))
}

func (s *sysPkgStream) snapshot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.buf)
}

func (s *sysPkgStream) finish(exitCode int, errMsg string) {
	s.mu.Lock()
	s.done = true
	s.exitCode = exitCode
	s.errMsg = errMsg
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *sysPkgStream) read(offset int64, wait time.Duration) (data string, nextOffset int64, truncated, done bool, exitCode int, errMsg string) {
	if wait > sysPkgOutputWaitMax {
		wait = sysPkgOutputWaitMax
	}
	expired := false
	var timer *time.Timer
	if wait > 0 {
		timer = time.AfterFunc(wait, func() {
			s.mu.Lock()
			expired = true
			s.cond.Broadcast()
			s.mu.Unlock()
		})
		defer timer.Stop()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.done && offset >= s.startOffset+int64(len(s.buf)) && wait > 0 && !expired {
		s.cond.Wait()
	}
	end := s.startOffset + int64(len(s.buf))
	if offset < s.startOffset {
		offset = s.startOffset
		truncated = true
	}
	if offset > end {
		offset = end
	}
	raw := s.buf[offset-s.startOffset:]
	atEnd := true
	if len(raw) > sysPkgOutputChunkMaxBytes {
		raw = raw[:sysPkgOutputChunkMaxBytes]
		atEnd = false
	}
	used := len(raw)
	if !(s.done && atEnd) {
		used -= incompleteUTF8(raw)
	}
	data = strings.ToValidUTF8(string(raw[:used]), "")
	nextOffset = offset + int64(used)
	if s.done && nextOffset == end {
		done = true
		exitCode = s.exitCode
		errMsg = s.errMsg
	}
	return
}

type sysPkgManager struct {
	dataDir        string
	host           sysPkgHost
	mu             sync.Mutex
	busy           bool
	current        *sysPkgBatch
	lastFinished   *persistedSysPkgState
	streamMaxBytes int
	preflightTTL   time.Duration
	installTimeout time.Duration
}

func (c *Connector) sysPkgMgr() *sysPkgManager {
	c.sysPkgOnce.Do(func() {
		if c.sysPkg == nil {
			c.sysPkg = newSysPkgManager(c.paths.Base, newSysPkgHost())
		}
	})
	return c.sysPkg
}

func (c *Connector) setSysPkgMgrForTest(m *sysPkgManager) {
	c.sysPkg = m
	c.sysPkgOnce.Do(func() {})
}

func (c *Connector) sysPkgInstalling() bool {
	return c.sysPkgMgr().IsInstalling()
}

func (m *sysPkgManager) IsInstalling() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current != nil && m.current.view.State == sysPkgStateInstalling
}

func newSysPkgManager(dataDir string, host sysPkgHost) *sysPkgManager {
	if host.now == nil {
		host.now = time.Now
	}
	if host.statFile == nil {
		host.statFile = os.Stat
	}
	if host.identity == nil {
		host.identity = sysinfo.Identity
	}
	if host.machineArch == "" {
		host.machineArch = linuxMachineArch(host.goarch)
	}
	m := &sysPkgManager{
		dataDir:        dataDir,
		host:           host,
		streamMaxBytes: sysPkgDefaultStreamMaxBytes,
		preflightTTL:   sysPkgDefaultPreflightTTL,
		installTimeout: sysPkgDefaultInstallTimeout,
	}
	m.cleanupAndRestore()
	return m
}

func (m *sysPkgManager) runDir() string {
	return filepath.Join(m.dataDir, "run")
}

func (m *sysPkgManager) statePath() string {
	return filepath.Join(m.runDir(), "system_pkg_state.json")
}

func (m *sysPkgManager) cleanupAndRestore() {
	if m.dataDir == "" {
		return
	}
	runDir := m.runDir()
	if entries, err := os.ReadDir(runDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, "syspkg-") || strings.HasPrefix(name, ".dl-syspkg-") {
				_ = os.RemoveAll(filepath.Join(runDir, name))
			}
		}
	}
	data, err := securefile.ReadFile(m.statePath())
	if err != nil {
		return
	}
	var state persistedSysPkgState
	if err := json.Unmarshal(data, &state); err != nil || state.Batch.BatchID == "" {
		return
	}
	if state.Batch.State == sysPkgStateInstalling {
		state.Batch.State = sysPkgStateFailed
		state.Batch.Error = "Agent 在系统包安装期间重启，请检查机器包状态"
		state.Batch.FinishedAt = m.host.now().Format(time.RFC3339)
		state.Batch.ExpiresAt = ""
		state.ExitCode = -1
		m.persistState(state)
	}
	if state.Batch.State == sysPkgStateSucceeded || state.Batch.State == sysPkgStateFailed {
		m.lastFinished = &state
		m.current = &sysPkgBatch{
			view:     *cloneBatchView(state.Batch),
			exitCode: state.ExitCode,
		}
	}
}

func (m *sysPkgManager) persistState(state persistedSysPkgState) {
	if m.dataDir == "" {
		return
	}
	if err := os.MkdirAll(m.runDir(), 0o700); err != nil {
		return
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	_ = securefile.WriteFile(m.statePath(), raw)
}

func clonePkgItems(in []proto.SystemPkgItem) []proto.SystemPkgItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]proto.SystemPkgItem, len(in))
	copy(out, in)
	return out
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneBatchView(v proto.SystemPkgBatchView) *proto.SystemPkgBatchView {
	out := v
	out.NewPackages = clonePkgItems(v.NewPackages)
	out.UpgradePackages = clonePkgItems(v.UpgradePackages)
	out.CoreWarnings = cloneStrings(v.CoreWarnings)
	out.ChangedPackages = clonePkgItems(v.ChangedPackages)
	out.Executables = cloneStrings(v.Executables)
	return &out
}

func linuxMachineArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "i686"
	case "loong64":
		return "loongarch64"
	case "mips64le":
		return "mips64el"
	default:
		return goarch
	}
}

func (m *sysPkgManager) probeHost() *proto.SystemPkgInfoResult {
	id := m.host.identity()
	goos := m.host.goos
	if goos == "" {
		goos = id.OS
	}
	goarch := m.host.goarch
	if goarch == "" {
		goarch = id.Arch
	}
	res := &proto.SystemPkgInfoResult{
		OS:            goos,
		Arch:          goarch,
		OSName:        id.OSName,
		OSVersion:     id.OSVersion,
		KernelVersion: id.KernelVersion,
	}
	if goos != "linux" {
		res.Supported = false
		res.Reason = "仅支持 Linux 机器安装系统包"
		return res
	}
	res.MachineArch = m.host.machineArch
	if res.MachineArch == "" {
		res.MachineArch = linuxMachineArch(goarch)
	}

	var managers []string
	if m.host.lookPath != nil {
		for _, candidate := range []string{"dnf", "yum", "rpm", "apt-get", "dpkg"} {
			if _, err := m.host.lookPath(candidate); err == nil {
				managers = append(managers, candidate)
			}
		}
	}
	res.Managers = managers
	res.PackageFamily = detectPackageFamily(managers, id.OSName)

	if m.host.geteuid == nil || m.host.geteuid() != 0 {
		res.Supported = false
		res.Reason = "Agent 不是以 root 运行，无法安装系统包"
		return res
	}
	if !containsStr(managers, "rpm") && !containsStr(managers, "dpkg") {
		res.Supported = false
		res.Reason = "当前机器未检测到 rpm 或 dpkg 包管理器，无法安装系统包"
		return res
	}
	if res.PackageFamily == "deb" && m.host.lookPath != nil {
		if _, err := m.host.lookPath("dpkg-query"); err != nil {
			res.Supported = false
			res.Reason = "当前机器缺少 dpkg-query 工具，无法查询与预检 DEB 系统包"
			return res
		}
	}
	if m.host.hostGuard != nil {
		if reason := m.host.hostGuard(); reason != "" {
			res.Supported = false
			res.Reason = reason
			return res
		}
	}
	res.Supported = true
	return res
}

func detectPackageFamily(managers []string, osName string) string {
	hasDNF := containsStr(managers, "dnf")
	hasYum := containsStr(managers, "yum")
	hasRPM := containsStr(managers, "rpm")
	hasApt := containsStr(managers, "apt-get")
	hasDpkg := containsStr(managers, "dpkg")

	switch {
	case (hasDNF || hasYum) && hasRPM && !hasApt:
		return "rpm"
	case hasApt && hasDpkg && !hasDNF && !hasYum:
		return "deb"
	case hasRPM && !hasDpkg:
		return "rpm"
	case hasDpkg && !hasRPM:
		return "deb"
	case hasRPM && hasDpkg:
		lower := strings.ToLower(osName)
		for _, kw := range []string{"debian", "ubuntu", "uos", "uniontech", "deepin", "kali", "mint"} {
			if strings.Contains(lower, kw) {
				return "deb"
			}
		}
		if hasDNF || hasYum {
			return "rpm"
		}
		if hasApt {
			return "deb"
		}
		return "rpm"
	}
	return ""
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func (m *sysPkgManager) expirePreflightLocked(now time.Time) string {
	if m.current == nil || m.current.view.State != sysPkgStatePreflightReady {
		return ""
	}
	if !m.current.expiresAt.IsZero() && now.After(m.current.expiresAt) {
		return m.dropCurrentPreflightLocked()
	}
	return ""
}

func (m *sysPkgManager) dropCurrentPreflightLocked() string {
	if m.current == nil || m.current.view.State != sysPkgStatePreflightReady {
		return ""
	}
	if m.current.expireTimer != nil {
		m.current.expireTimer.Stop()
		m.current.expireTimer = nil
	}
	dir := m.current.dir
	if m.lastFinished != nil {
		m.current = &sysPkgBatch{
			view:     *cloneBatchView(m.lastFinished.Batch),
			exitCode: m.lastFinished.ExitCode,
		}
	} else {
		m.current = nil
	}
	return dir
}

func (m *sysPkgManager) Info() *proto.SystemPkgInfoResult {
	res := m.probeHost()
	m.mu.Lock()
	staleDir := m.expirePreflightLocked(m.host.now())
	if m.current != nil {
		if m.current.stream != nil {
			m.current.view.OutputOffset = m.current.stream.totalOffset()
		}
		res.Batch = cloneBatchView(m.current.view)
	}
	m.mu.Unlock()
	if staleDir != "" {
		_ = os.RemoveAll(staleDir)
	}
	return res
}

func (m *sysPkgManager) Cancel(p proto.SystemPkgCancelPayload) error {
	var staleDir, dirToRemove string
	m.mu.Lock()
	if m.busy {
		m.mu.Unlock()
		return errors.New("正在进行系统包预检，请稍后再试")
	}
	if m.current != nil && m.current.view.State == sysPkgStateInstalling {
		m.mu.Unlock()
		return errors.New("系统包正在安装中，无法取消")
	}
	staleDir = m.expirePreflightLocked(m.host.now())
	if m.current != nil && m.current.view.State == sysPkgStatePreflightReady {
		if p.BatchID != "" && p.BatchID != m.current.view.BatchID {
			m.mu.Unlock()
			if staleDir != "" {
				_ = os.RemoveAll(staleDir)
			}
			return errors.New("预检批次不存在或已失效")
		}
		dirToRemove = m.dropCurrentPreflightLocked()
	}
	m.mu.Unlock()
	if staleDir != "" {
		_ = os.RemoveAll(staleDir)
	}
	if dirToRemove != "" && dirToRemove != staleDir {
		_ = os.RemoveAll(dirToRemove)
	}
	return nil
}

func newSysPkgBatchID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func detectSysPkgArchiveType(filename string) (string, error) {
	lower := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return "tgz", nil
	case strings.HasSuffix(lower, ".zip"):
		return "zip", nil
	default:
		return "", fmt.Errorf("仅支持 .tar.gz、.tgz 或 .zip 格式的系统包归档文件")
	}
}

func (m *sysPkgManager) Preflight(p proto.SystemPkgPreflightPayload, download func(dst string) error) (*proto.SystemPkgBatchView, error) {
	info := m.probeHost()
	if !info.Supported {
		return nil, errors.New(info.Reason)
	}
	archiveKind, err := detectSysPkgArchiveType(p.Filename)
	if err != nil {
		return nil, err
	}
	batchID, err := newSysPkgBatchID()
	if err != nil {
		return nil, err
	}

	var oldDir string
	m.mu.Lock()
	if m.busy {
		m.mu.Unlock()
		return nil, errors.New("当前正在执行另一项系统包预检，请稍候")
	}
	if m.current != nil && m.current.view.State == sysPkgStateInstalling {
		m.mu.Unlock()
		return nil, errors.New("当前正在安装系统包，请等待安装完成后再试")
	}
	oldDir = m.dropCurrentPreflightLocked()
	m.busy = true
	m.mu.Unlock()

	if oldDir != "" {
		_ = os.RemoveAll(oldDir)
	}

	finishBusy := func() {
		m.mu.Lock()
		m.busy = false
		m.mu.Unlock()
	}

	if err := os.MkdirAll(m.runDir(), 0o700); err != nil {
		finishBusy()
		return nil, fmt.Errorf("创建系统包运行目录失败: %w", err)
	}
	dlPath := filepath.Join(m.runDir(), ".dl-syspkg-"+batchID)
	batchDir := filepath.Join(m.runDir(), "syspkg-"+batchID)
	cleanupBatch := true
	defer func() {
		_ = os.Remove(dlPath)
		if cleanupBatch {
			_ = os.RemoveAll(batchDir)
		}
	}()

	if err := download(dlPath); err != nil {
		finishBusy()
		return nil, err
	}
	if err := os.MkdirAll(batchDir, 0o700); err != nil {
		finishBusy()
		return nil, fmt.Errorf("创建系统包预检目录失败: %w", err)
	}
	if err := os.Chmod(batchDir, 0o700); err != nil {
		finishBusy()
		return nil, err
	}

	format, pkgs, err := extractSysPkgArchive(archiveKind, dlPath, batchDir)
	// Remove the archive immediately once unpacked so two copies never coexist during preflight.
	_ = os.Remove(dlPath)
	if err != nil {
		finishBusy()
		return nil, err
	}

	if err := validateHostSupportsFormat(info, format); err != nil {
		finishBusy()
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), sysPkgPreflightCmdTimeout)
	defer cancel()

	if err := m.populateAndValidatePackageMetas(ctx, format, batchDir, pkgs); err != nil {
		finishBusy()
		return nil, err
	}

	sort.Slice(pkgs, func(i, j int) bool {
		if pkgs[i].Name != pkgs[j].Name {
			return pkgs[i].Name < pkgs[j].Name
		}
		return pkgs[i].Index < pkgs[j].Index
	})

	pkgNames := make([]string, len(pkgs))
	for i, pkg := range pkgs {
		pkgNames[i] = pkg.Name
	}

	queryCtx, queryCancel := context.WithTimeout(context.Background(), sysPkgQueryCmdTimeout)
	beforeInstalled, err := m.queryInstalledVersions(queryCtx, format, pkgNames)
	queryCancel()
	if err != nil {
		finishBusy()
		return nil, err
	}

	tool, preflightOut, simOldVers, err := m.runOfflineDryRun(ctx, info.Managers, format, batchDir, pkgs, beforeInstalled)
	if err != nil {
		finishBusy()
		return nil, err
	}
	for name, oldVer := range simOldVers {
		if _, exists := beforeInstalled[name]; !exists && oldVer != "" {
			beforeInstalled[name] = oldVer
		}
	}

	var newPkgs []proto.SystemPkgItem
	var upgradePkgs []proto.SystemPkgItem
	var skippedPkgs []string
	var coreWarnings []string

	for _, pkg := range pkgs {
		curVer, installed := beforeInstalled[pkg.Name]
		if !installed {
			newPkgs = append(newPkgs, proto.SystemPkgItem{
				Name:    pkg.Name,
				Version: pkg.Version,
				Arch:    pkg.Arch,
				File:    pkg.OrigFile,
			})
			continue
		}
		if hasInstalledSameOrNewerVersion(format, curVer, pkg.Version) {
			if hasInstalledSameVersion(format, curVer, pkg.Version) {
				skippedPkgs = append(skippedPkgs, fmt.Sprintf("%s (%s)", pkg.Name, pkg.Version))
			} else {
				skippedPkgs = append(skippedPkgs, fmt.Sprintf("%s (当前 %s >= 归档 %s)", pkg.Name, curVer, pkg.Version))
			}
			continue
		}
		core := isCoreSystemPackage(pkg.Name)
		upgradePkgs = append(upgradePkgs, proto.SystemPkgItem{
			Name:           pkg.Name,
			Version:        pkg.Version,
			Arch:           pkg.Arch,
			CurrentVersion: curVer,
			File:           pkg.OrigFile,
			Core:           core,
		})
		if core {
			coreWarnings = append(coreWarnings, fmt.Sprintf("将变更系统基础包 %s（%s -> %s），可能影响系统及运行中服务稳定性，且无法自动回滚", pkg.Name, curVer, pkg.Version))
		}
	}

	if len(skippedPkgs) > 0 {
		note := fmt.Sprintf("提示：以下 %d 个包当前已安装相同或更新版本，安装时将自动跳过：%s", len(skippedPkgs), strings.Join(skippedPkgs, "、"))
		if strings.TrimSpace(preflightOut) == "" {
			preflightOut = note
		} else {
			preflightOut = note + "\n\n" + preflightOut
		}
	}

	now := m.host.now()
	expiresAt := now.Add(m.preflightTTL)
	view := proto.SystemPkgBatchView{
		BatchID:         batchID,
		State:           sysPkgStatePreflightReady,
		ArchiveName:     sanitizeDisplayFilename(p.Filename),
		Format:          format,
		Tool:            tool,
		TotalPackages:   len(pkgs),
		NewPackages:     newPkgs,
		UpgradePackages: upgradePkgs,
		CoreWarnings:    coreWarnings,
		PreflightOutput: preflightOut,
		ExpiresAt:       expiresAt.Format(time.RFC3339),
	}

	batch := &sysPkgBatch{
		view:            view,
		dir:             batchDir,
		pkgs:            pkgs,
		beforeInstalled: beforeInstalled,
		expiresAt:       expiresAt,
	}
	batch.expireTimer = time.AfterFunc(m.preflightTTL, func() {
		var dir string
		m.mu.Lock()
		if m.current == batch && m.current.view.State == sysPkgStatePreflightReady {
			dir = m.dropCurrentPreflightLocked()
		}
		m.mu.Unlock()
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	})

	cleanupBatch = false
	m.mu.Lock()
	m.current = batch
	m.busy = false
	out := cloneBatchView(batch.view)
	m.mu.Unlock()
	return out, nil
}

func sanitizeDisplayFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	base := path.Base(strings.TrimSpace(name))
	if base == "." || base == "/" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, base)
}

func validateHostSupportsFormat(info *proto.SystemPkgInfoResult, format string) error {
	switch format {
	case "rpm":
		if !containsStr(info.Managers, "rpm") {
			return errors.New("当前机器未安装 rpm 工具，不支持安装 .rpm 包")
		}
		if info.PackageFamily != "" && info.PackageFamily != "rpm" {
			return fmt.Errorf("当前机器系统包体系为 %s，不支持安装 .rpm 包", strings.ToUpper(info.PackageFamily))
		}
	case "deb":
		if !containsStr(info.Managers, "dpkg") {
			return errors.New("当前机器未安装 dpkg 工具，不支持安装 .deb 包")
		}
		if info.PackageFamily != "" && info.PackageFamily != "deb" {
			return fmt.Errorf("当前机器系统包体系为 %s，不支持安装 .deb 包", strings.ToUpper(info.PackageFamily))
		}
	default:
		return fmt.Errorf("不支持的系统包格式 %q", format)
	}
	return nil
}

func checkSysPkgArchiveEntry(rawName string) (rel string, skipMacJunk bool, err error) {
	if strings.ContainsRune(rawName, 0) {
		return "", false, errors.New("压缩包包含非法文件名")
	}
	if strings.HasPrefix(rawName, "/") || strings.HasPrefix(rawName, `\`) {
		return "", false, errors.New("压缩包包含绝对路径条目，拒绝解压")
	}
	if len(rawName) >= 2 && rawName[1] == ':' && (rawName[0] >= 'A' && rawName[0] <= 'Z' || rawName[0] >= 'a' && rawName[0] <= 'z') {
		return "", false, errors.New("压缩包包含盘符绝对路径条目，拒绝解压")
	}
	normalized := strings.ReplaceAll(rawName, `\`, "/")
	parts := strings.Split(normalized, "/")
	var cleanParts []string
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", false, errors.New("压缩包包含路径穿越条目，拒绝解压")
		}
		cleanParts = append(cleanParts, seg)
	}
	if len(cleanParts) == 0 {
		return "", false, nil
	}
	for _, seg := range cleanParts {
		if seg == "__MACOSX" {
			return "", true, nil
		}
	}
	base := cleanParts[len(cleanParts)-1]
	if base == ".DS_Store" || strings.HasPrefix(base, "._") {
		return "", true, nil
	}
	return strings.Join(cleanParts, "/"), false, nil
}

func sanitizeSysPkgFileName(index int, origBase, ext string) string {
	stem := origBase
	if len(stem) >= len(ext) && strings.EqualFold(stem[len(stem)-len(ext):], ext) {
		stem = stem[:len(stem)-len(ext)]
	}
	var sb strings.Builder
	for i := 0; i < len(stem) && sb.Len() < 120; i++ {
		c := stem[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '+' || c == '-' {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('_')
		}
	}
	cleaned := strings.TrimLeft(sb.String(), "-")
	if cleaned == "" {
		cleaned = "pkg"
	}
	return fmt.Sprintf("%04d_%s%s", index, cleaned, ext)
}

type sysPkgUnpackState struct {
	destDir    string
	entries    int
	totalBytes int64
	format     string
	pkgs       []stagedSysPkg
	nextPkgIdx int
}

func (u *sysPkgUnpackState) countEntry() error {
	u.entries++
	if u.entries > sysPkgArchiveEntryLimit {
		return fmt.Errorf("压缩包条目超过 %d 个上限，拒绝解压", sysPkgArchiveEntryLimit)
	}
	return nil
}

func (u *sysPkgUnpackState) consumeReader(r io.Reader, dst *os.File) error {
	maxRemain := sysPkgArchiveTotalLimit - u.totalBytes
	singleMax := sysPkgArchiveSingleLimit
	limit := singleMax
	if maxRemain < limit {
		limit = maxRemain
	}
	var w io.Writer = io.Discard
	if dst != nil {
		w = dst
	}
	n, err := io.Copy(w, io.LimitReader(r, limit+1))
	u.totalBytes += n
	if err != nil {
		return err
	}
	if n > singleMax {
		return fmt.Errorf("单个包文件超过 %d MiB 上限，拒绝解压", sysPkgArchiveSingleLimit>>20)
	}
	if u.totalBytes > sysPkgArchiveTotalLimit || n > maxRemain {
		return fmt.Errorf("压缩包解压总大小超过 %d MiB 上限，拒绝解压", sysPkgArchiveTotalLimit>>20)
	}
	return nil
}

func (u *sysPkgUnpackState) handleRegularFile(rel string, r io.Reader) error {
	base := path.Base(rel)
	lower := strings.ToLower(base)
	pkgFmt, ext := "", ""
	switch {
	case strings.HasSuffix(lower, ".rpm"):
		pkgFmt, ext = "rpm", ".rpm"
	case strings.HasSuffix(lower, ".deb"):
		pkgFmt, ext = "deb", ".deb"
	default:
		return u.consumeReader(r, nil)
	}
	if u.format != "" && u.format != pkgFmt {
		return errors.New("压缩包内不能同时混装 .rpm 与 .deb 包")
	}
	u.format = pkgFmt
	u.nextPkgIdx++
	safeName := sanitizeSysPkgFileName(u.nextPkgIdx, base, ext)
	dstPath := filepath.Join(u.destDir, safeName)
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	copyErr := u.consumeReader(r, out)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return closeErr
	}
	u.pkgs = append(u.pkgs, stagedSysPkg{
		Index:    u.nextPkgIdx,
		OrigFile: sanitizeDisplayFilename(base),
		SafeFile: safeName,
	})
	return nil
}

func extractSysPkgArchive(kind, archivePath, destDir string) (string, []stagedSysPkg, error) {
	state := &sysPkgUnpackState{destDir: destDir}
	switch kind {
	case "tgz":
		f, err := os.Open(archivePath)
		if err != nil {
			return "", nil, err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", nil, fmt.Errorf("读取 tar.gz 压缩包失败: %w", err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", nil, fmt.Errorf("读取 tar 归档失败: %w", err)
			}
			if err := state.countEntry(); err != nil {
				return "", nil, err
			}
			if hdr.Typeflag == tar.TypeXHeader || hdr.Typeflag == tar.TypeXGlobalHeader {
				if err := state.consumeReader(tr, nil); err != nil {
					return "", nil, err
				}
				continue
			}
			rel, skipJunk, err := checkSysPkgArchiveEntry(hdr.Name)
			if err != nil {
				return "", nil, err
			}
			switch hdr.Typeflag {
			case tar.TypeDir:
				continue
			case tar.TypeReg, tar.TypeRegA:
				if rel == "" || skipJunk {
					if err := state.consumeReader(tr, nil); err != nil {
						return "", nil, err
					}
					continue
				}
				if err := state.handleRegularFile(rel, tr); err != nil {
					return "", nil, err
				}
			default:
				return "", nil, errors.New("压缩包包含符号链接、硬链接或特殊设备文件，拒绝解压")
			}
		}
	case "zip":
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return "", nil, fmt.Errorf("读取 zip 压缩包失败: %w", err)
		}
		defer zr.Close()
		if len(zr.File) > sysPkgArchiveEntryLimit {
			return "", nil, fmt.Errorf("压缩包条目超过 %d 个上限，拒绝解压", sysPkgArchiveEntryLimit)
		}
		for _, zf := range zr.File {
			if err := state.countEntry(); err != nil {
				return "", nil, err
			}
			rel, skipJunk, err := checkSysPkgArchiveEntry(zf.Name)
			if err != nil {
				return "", nil, err
			}
			mode := zf.Mode()
			if mode&os.ModeSymlink != 0 {
				return "", nil, errors.New("压缩包包含符号链接，拒绝解压")
			}
			if zf.FileInfo().IsDir() {
				continue
			}
			if !mode.IsRegular() {
				return "", nil, errors.New("压缩包包含特殊非常规文件，拒绝解压")
			}
			rc, err := zf.Open()
			if err != nil {
				return "", nil, fmt.Errorf("解压条目失败: %w", err)
			}
			if rel == "" || skipJunk {
				err = state.consumeReader(rc, nil)
				_ = rc.Close()
				if err != nil {
					return "", nil, err
				}
				continue
			}
			err = state.handleRegularFile(rel, rc)
			_ = rc.Close()
			if err != nil {
				return "", nil, err
			}
		}
	default:
		return "", nil, fmt.Errorf("不支持的归档类型 %q", kind)
	}
	if len(state.pkgs) == 0 {
		return "", nil, errors.New("压缩包内未找到任何 .rpm 或 .deb 安装包")
	}
	return state.format, state.pkgs, nil
}

func (m *sysPkgManager) populateAndValidatePackageMetas(ctx context.Context, format, batchDir string, pkgs []stagedSysPkg) error {
	seenNames := make(map[string]string, len(pkgs))
	for i := range pkgs {
		fullPath := filepath.Join(batchDir, pkgs[i].SafeFile)
		switch format {
		case "rpm":
			meta, err := readRPMPackageMeta(fullPath)
			if err != nil {
				return fmt.Errorf("解析 RPM 包 %s 失败: %w", pkgs[i].OrigFile, err)
			}
			if meta.Source {
				return fmt.Errorf("安装包 %s 是源码包（SRPM），不支持安装", pkgs[i].OrigFile)
			}
			if !validSysPkgNameRe.MatchString(meta.Name) {
				return fmt.Errorf("安装包 %s 的包名 %q 非法", pkgs[i].OrigFile, meta.Name)
			}
			if !rpmArchCompatible(m.host.goarch, meta.Arch) {
				return fmt.Errorf("安装包 %s 架构为 %q，与当前机器架构 %s (%s) 不兼容", pkgs[i].OrigFile, meta.Arch, m.host.goarch, m.host.machineArch)
			}
			pkgs[i].Name = meta.Name
			pkgs[i].Version = meta.Version
			pkgs[i].Arch = meta.Arch
		case "deb":
			meta, err := readDEBPackageMeta(ctx, m.host, batchDir, pkgs[i].SafeFile)
			if err != nil {
				return fmt.Errorf("解析 DEB 包 %s 失败: %w", pkgs[i].OrigFile, err)
			}
			if strings.EqualFold(meta.Arch, "source") || strings.EqualFold(meta.Arch, "src") {
				return fmt.Errorf("安装包 %s 是源码包，不支持安装", pkgs[i].OrigFile)
			}
			if !validSysPkgNameRe.MatchString(meta.Name) {
				return fmt.Errorf("安装包 %s 的包名 %q 非法", pkgs[i].OrigFile, meta.Name)
			}
			if !debArchCompatible(m.host.goarch, meta.Arch) {
				return fmt.Errorf("安装包 %s 架构为 %q，与当前机器架构 %s 不兼容", pkgs[i].OrigFile, meta.Arch, m.host.goarch)
			}
			pkgs[i].Name = meta.Name
			pkgs[i].Version = meta.Version
			pkgs[i].Arch = meta.Arch
		}
		if prevFile, dup := seenNames[pkgs[i].Name]; dup {
			return fmt.Errorf("压缩包内包含重复的软件包 %s（%s 与 %s），请仅保留一个版本", pkgs[i].Name, prevFile, pkgs[i].OrigFile)
		}
		seenNames[pkgs[i].Name] = pkgs[i].OrigFile
	}
	return nil
}

func rpmArchCompatible(hostGoArch, pkgArch string) bool {
	arch := strings.ToLower(strings.TrimSpace(pkgArch))
	if arch == "" || arch == "src" || arch == "nosrc" {
		return false
	}
	if arch == "noarch" {
		return true
	}
	switch hostGoArch {
	case "amd64":
		return arch == "x86_64" || arch == "amd64"
	case "arm64":
		return arch == "aarch64" || arch == "arm64"
	case "386":
		return arch == "i386" || arch == "i486" || arch == "i586" || arch == "i686"
	case "loong64":
		return arch == "loongarch64" || arch == "loong64"
	default:
		return arch == strings.ToLower(hostGoArch) || arch == strings.ToLower(linuxMachineArch(hostGoArch))
	}
}

func debArchCompatible(hostGoArch, pkgArch string) bool {
	arch := strings.ToLower(strings.TrimSpace(pkgArch))
	if arch == "" || arch == "source" || arch == "src" {
		return false
	}
	if arch == "all" {
		return true
	}
	switch hostGoArch {
	case "amd64":
		return arch == "amd64"
	case "arm64":
		return arch == "arm64"
	case "386":
		return arch == "i386"
	case "loong64":
		return arch == "loong64" || arch == "loongarch64"
	default:
		return arch == strings.ToLower(hostGoArch)
	}
}

type debPackageMeta struct {
	Name    string
	Version string
	Arch    string
}

var debArMagic = []byte("!<arch>\n")

func readDEBPackageMeta(ctx context.Context, host sysPkgHost, batchDir, safeFile string) (debPackageMeta, error) {
	fullPath := filepath.Join(batchDir, safeFile)
	f, err := os.Open(fullPath)
	if err != nil {
		return debPackageMeta{}, err
	}
	defer f.Close()

	r := bufio.NewReader(f)
	var magic [8]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil || !bytes.Equal(magic[:], debArMagic) {
		return debPackageMeta{}, errors.New("不是有效的 DEB 安装包")
	}

	const maxControlBytes = 64 << 20
	for {
		var hdr [60]byte
		_, err := io.ReadFull(r, hdr[:])
		if err == io.EOF {
			break
		}
		if err != nil {
			return debPackageMeta{}, errors.New("DEB 归档结构不完整")
		}
		if hdr[58] != 0x60 || hdr[59] != '\n' {
			return debPackageMeta{}, errors.New("DEB 归档成员头无效")
		}
		name := strings.TrimRight(string(hdr[0:16]), " ")
		size, err := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
		if err != nil || size < 0 {
			return debPackageMeta{}, errors.New("DEB 归档成员大小无效")
		}
		contentSize := size
		if strings.HasPrefix(name, "#1/") {
			extLen, err := strconv.Atoi(strings.TrimPrefix(name, "#1/"))
			if err != nil || extLen < 0 || extLen > 1024 || int64(extLen) > contentSize {
				return debPackageMeta{}, errors.New("DEB 归档扩展文件名无效")
			}
			extBuf := make([]byte, extLen)
			if _, err := io.ReadFull(r, extBuf); err != nil {
				return debPackageMeta{}, errors.New("DEB 归档读取失败")
			}
			name = strings.TrimRight(string(extBuf), "\x00 ")
			contentSize -= int64(extLen)
		}
		name = strings.TrimSuffix(name, "/")

		if name == "control.tar" || strings.HasPrefix(name, "control.tar.") {
			if contentSize > maxControlBytes {
				return debPackageMeta{}, errors.New("DEB control 元数据超出大小限制")
			}
			switch name {
			case "control.tar":
				return readDEBControlFromTar(io.LimitReader(r, contentSize))
			case "control.tar.gz":
				gz, err := gzip.NewReader(io.LimitReader(r, contentSize))
				if err != nil {
					return debPackageMeta{}, fmt.Errorf("解压 DEB control.tar.gz 失败: %w", err)
				}
				defer gz.Close()
				return readDEBControlFromTar(gz)
			case "control.tar.bz2":
				return readDEBControlFromTar(bzip2.NewReader(io.LimitReader(r, contentSize)))
			default:
				// xz / zst control archives fall back to dpkg-deb -f.
				return readDEBControlViaDpkgDeb(ctx, host, batchDir, safeFile, name)
			}
		}

		skip := contentSize
		if size%2 == 1 {
			skip++
		}
		if _, err := io.CopyN(io.Discard, r, skip); err != nil {
			return debPackageMeta{}, errors.New("DEB 归档内容截断")
		}
	}
	return debPackageMeta{}, errors.New("DEB 包中缺少 control.tar 元数据")
}

func readDEBControlFromTar(r io.Reader) (debPackageMeta, error) {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return debPackageMeta{}, fmt.Errorf("读取 DEB control 归档失败: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean := strings.TrimPrefix(strings.TrimSpace(hdr.Name), "./")
		if clean != "control" {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(tr, 4<<20))
		if err != nil {
			return debPackageMeta{}, err
		}
		return parseDEBControl(string(raw))
	}
	return debPackageMeta{}, errors.New("DEB control.tar 中未找到 control 文件")
}

func readDEBControlViaDpkgDeb(ctx context.Context, host sysPkgHost, batchDir, safeFile, memberName string) (debPackageMeta, error) {
	if host.lookPath != nil {
		if _, err := host.lookPath("dpkg-deb"); err != nil {
			return debPackageMeta{}, fmt.Errorf("DEB 包使用 %s 压缩，且目标机器缺少 dpkg-deb 命令", memberName)
		}
	}
	if host.runCmd == nil {
		return debPackageMeta{}, fmt.Errorf("无法调用 dpkg-deb 解析 %s", memberName)
	}
	res, err := host.runCmd(ctx, batchDir, debEnv(), "dpkg-deb", "-f", "./"+safeFile, "Package", "Version", "Architecture")
	if err != nil {
		return debPackageMeta{}, fmt.Errorf("调用 dpkg-deb 解析失败: %w", err)
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Output)
		if msg == "" {
			msg = fmt.Sprintf("退出码 %d", res.ExitCode)
		}
		return debPackageMeta{}, fmt.Errorf("dpkg-deb 解析失败: %s", msg)
	}
	return parseDEBControl(res.Output)
}

func parseDEBControl(text string) (debPackageMeta, error) {
	fields := map[string]string{}
	lastKey := ""
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(rawLine) == "" {
			if len(fields) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(rawLine, "#") {
			continue
		}
		if (strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "\t")) && lastKey != "" {
			cont := strings.TrimSpace(rawLine)
			if cont == "." {
				fields[lastKey] += "\n"
			} else {
				fields[lastKey] += " " + cont
			}
			continue
		}
		key, val, ok := strings.Cut(rawLine, ":")
		if !ok {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(key))
		fields[k] = strings.TrimSpace(val)
		lastKey = k
	}
	meta := debPackageMeta{
		Name:    fields["package"],
		Version: fields["version"],
		Arch:    fields["architecture"],
	}
	if meta.Name == "" || meta.Version == "" || meta.Arch == "" {
		return debPackageMeta{}, errors.New("DEB control 元数据缺少 Package、Version 或 Architecture")
	}
	return meta, nil
}

func normalizeRPMVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "(none):")
	v = strings.TrimPrefix(v, "0:")
	return v
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isASCIILetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func isASCIIAlnum(c byte) bool {
	return isASCIIDigit(c) || isASCIILetter(c)
}

func debCharOrder(c byte) int {
	if isASCIIDigit(c) {
		return 0
	}
	if isASCIILetter(c) {
		return int(c)
	}
	if c == '~' {
		return -1
	}
	if c != 0 {
		return int(c) + 256
	}
	return 0
}

func debVerRevCmp(a, b string) int {
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		for (i < len(a) && !isASCIIDigit(a[i])) || (j < len(b) && !isASCIIDigit(b[j])) {
			var ca, cb byte
			if i < len(a) {
				ca = a[i]
			}
			if j < len(b) {
				cb = b[j]
			}
			oa, ob := debCharOrder(ca), debCharOrder(cb)
			if oa != ob {
				if oa < ob {
					return -1
				}
				return 1
			}
			if i < len(a) {
				i++
			}
			if j < len(b) {
				j++
			}
		}
		for i < len(a) && a[i] == '0' {
			i++
		}
		for j < len(b) && b[j] == '0' {
			j++
		}
		firstDiff := 0
		for i < len(a) && isASCIIDigit(a[i]) && j < len(b) && isASCIIDigit(b[j]) {
			if firstDiff == 0 && a[i] != b[j] {
				if a[i] < b[j] {
					firstDiff = -1
				} else {
					firstDiff = 1
				}
			}
			i++
			j++
		}
		if i < len(a) && isASCIIDigit(a[i]) {
			return 1
		}
		if j < len(b) && isASCIIDigit(b[j]) {
			return -1
		}
		if firstDiff != 0 {
			return firstDiff
		}
	}
	return 0
}

func splitDEBVersion(v string) (epoch, upstream, revision string) {
	rest := strings.TrimSpace(v)
	epoch = "0"
	if colon := strings.IndexByte(rest, ':'); colon >= 0 {
		if e := strings.TrimSpace(rest[:colon]); e != "" {
			epoch = e
		}
		rest = rest[colon+1:]
	}
	if dash := strings.LastIndexByte(rest, '-'); dash >= 0 {
		return epoch, rest[:dash], rest[dash+1:]
	}
	return epoch, rest, ""
}

// compareDEBVersion compares two Debian version strings according to Debian Policy §5.6.12 (dpkg).
func compareDEBVersion(a, b string) int {
	epA, upA, revA := splitDEBVersion(a)
	epB, upB, revB := splitDEBVersion(b)
	if cmp := debVerRevCmp(epA, epB); cmp != 0 {
		return cmp
	}
	if cmp := debVerRevCmp(upA, upB); cmp != 0 {
		return cmp
	}
	return debVerRevCmp(revA, revB)
}

func splitRPMEVR(v string) (epoch, version, release string) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "(none):")
	epoch = "0"
	if colon := strings.IndexByte(s, ':'); colon >= 0 {
		e := strings.TrimSpace(s[:colon])
		if e != "" && e != "(none)" {
			epoch = e
		}
		s = s[colon+1:]
	}
	if dash := strings.LastIndexByte(s, '-'); dash >= 0 {
		return epoch, s[:dash], s[dash+1:]
	}
	return epoch, s, ""
}

func rpmvercmp(a, b string) int {
	if a == b {
		return 0
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		for i < len(a) && !isASCIIAlnum(a[i]) && a[i] != '~' && a[i] != '^' {
			i++
		}
		for j < len(b) && !isASCIIAlnum(b[j]) && b[j] != '~' && b[j] != '^' {
			j++
		}
		if (i < len(a) && a[i] == '~') || (j < len(b) && b[j] == '~') {
			if i >= len(a) || a[i] != '~' {
				return 1
			}
			if j >= len(b) || b[j] != '~' {
				return -1
			}
			i++
			j++
			continue
		}
		if (i < len(a) && a[i] == '^') || (j < len(b) && b[j] == '^') {
			if i >= len(a) {
				return -1
			}
			if j >= len(b) {
				return 1
			}
			if a[i] != '^' {
				return 1
			}
			if b[j] != '^' {
				return -1
			}
			i++
			j++
			continue
		}
		if i >= len(a) || j >= len(b) {
			break
		}
		isNumA := isASCIIDigit(a[i])
		isNumB := isASCIIDigit(b[j])
		startA := i
		if isNumA {
			for i < len(a) && isASCIIDigit(a[i]) {
				i++
			}
		} else {
			for i < len(a) && isASCIILetter(a[i]) {
				i++
			}
		}
		startB := j
		if isNumB {
			for j < len(b) && isASCIIDigit(b[j]) {
				j++
			}
		} else {
			for j < len(b) && isASCIILetter(b[j]) {
				j++
			}
		}
		if isNumA != isNumB {
			if isNumA {
				return 1
			}
			return -1
		}
		segA := a[startA:i]
		segB := b[startB:j]
		if isNumA {
			segA = strings.TrimLeft(segA, "0")
			segB = strings.TrimLeft(segB, "0")
			if len(segA) != len(segB) {
				if len(segA) > len(segB) {
					return 1
				}
				return -1
			}
		}
		if segA != segB {
			if segA < segB {
				return -1
			}
			return 1
		}
	}
	if i >= len(a) && j >= len(b) {
		return 0
	}
	if i >= len(a) {
		return -1
	}
	return 1
}

// compareRPMEVR compares two RPM EVR strings ([epoch:]version[-release]) using standard rpmvercmp rules.
func compareRPMEVR(a, b string) int {
	epA, verA, relA := splitRPMEVR(a)
	epB, verB, relB := splitRPMEVR(b)
	if cmp := rpmvercmp(epA, epB); cmp != 0 {
		return cmp
	}
	if cmp := rpmvercmp(verA, verB); cmp != 0 {
		return cmp
	}
	return rpmvercmp(relA, relB)
}

func compareSysPkgVersion(format, a, b string) int {
	switch format {
	case "deb":
		return compareDEBVersion(a, b)
	default:
		return compareRPMEVR(a, b)
	}
}

func hasInstalledSameVersion(format, installedVer, targetVer string) bool {
	if installedVer == targetVer {
		return true
	}
	for _, part := range strings.Split(installedVer, ", ") {
		cur := strings.TrimSpace(part)
		if cur != "" && compareSysPkgVersion(format, cur, targetVer) == 0 {
			return true
		}
	}
	return false
}

func hasInstalledSameOrNewerVersion(format, installedVer, targetVer string) bool {
	if installedVer == targetVer {
		return true
	}
	for _, part := range strings.Split(installedVer, ", ") {
		cur := strings.TrimSpace(part)
		if cur != "" && compareSysPkgVersion(format, cur, targetVer) >= 0 {
			return true
		}
	}
	return false
}

func (m *sysPkgManager) queryInstalledVersions(ctx context.Context, format string, names []string) (map[string]string, error) {
	installed := make(map[string]string, len(names))
	if len(names) == 0 {
		return installed, nil
	}
	switch format {
	case "rpm":
		args := append([]string{"-q", "--qf", "%{NAME}\t%{EPOCHNUM}:%{VERSION}-%{RELEASE}\n", "--"}, names...)
		res, err := m.host.runCmd(ctx, "", nil, "rpm", args...)
		if err != nil {
			return nil, fmt.Errorf("查询已安装 RPM 包失败: %w", err)
		}
		if strings.Contains(strings.ToLower(res.Output), "unknown tag") || strings.Contains(strings.ToLower(res.Output), "incorrect format") {
			fallbackArgs := append([]string{"-q", "--qf", "%{NAME}\t%{EPOCH}:%{VERSION}-%{RELEASE}\n", "--"}, names...)
			res, err = m.host.runCmd(ctx, "", nil, "rpm", fallbackArgs...)
			if err != nil {
				return nil, fmt.Errorf("查询已安装 RPM 包失败: %w", err)
			}
			if strings.Contains(strings.ToLower(res.Output), "unknown tag") || strings.Contains(strings.ToLower(res.Output), "incorrect format") {
				fallbackArgs2 := append([]string{"-q", "--qf", "%{NAME}\t%{VERSION}-%{RELEASE}\n", "--"}, names...)
				res, err = m.host.runCmd(ctx, "", nil, "rpm", fallbackArgs2...)
				if err != nil {
					return nil, fmt.Errorf("查询已安装 RPM 包失败: %w", err)
				}
			}
		}
		perPkg := make(map[string][]string, len(names))
		for _, line := range strings.Split(res.Output, "\n") {
			line = strings.TrimRight(line, "\r")
			pkgName, ver, ok := strings.Cut(line, "\t")
			if !ok {
				continue
			}
			pkgName = strings.TrimSpace(pkgName)
			norm := normalizeRPMVersion(ver)
			if pkgName != "" && norm != "" && !containsStr(perPkg[pkgName], norm) {
				perPkg[pkgName] = append(perPkg[pkgName], norm)
			}
		}
		for pkgName, vers := range perPkg {
			sort.Slice(vers, func(i, j int) bool {
				return compareRPMEVR(vers[i], vers[j]) < 0
			})
			installed[pkgName] = strings.Join(vers, ", ")
		}
	case "deb":
		args := append([]string{"-W", "-f=${Package}\t${db:Status-Abbrev}\t${Version}\n", "--"}, names...)
		res, err := m.host.runCmd(ctx, "", debEnv(), "dpkg-query", args...)
		if err != nil {
			return nil, fmt.Errorf("查询已安装 DEB 包失败: %w", err)
		}
		for _, line := range strings.Split(res.Output, "\n") {
			line = strings.TrimRight(line, "\r")
			parts := strings.SplitN(line, "\t", 3)
			if len(parts) != 3 {
				continue
			}
			pkgName := strings.TrimSpace(parts[0])
			if colon := strings.IndexByte(pkgName, ':'); colon > 0 {
				pkgName = pkgName[:colon]
			}
			status := parts[1]
			ver := strings.TrimSpace(parts[2])
			if strings.HasPrefix(status, "ii") && pkgName != "" && ver != "" {
				installed[pkgName] = ver
			}
		}
	}
	return installed, nil
}

func debEnv() []string {
	return []string{"DEBIAN_FRONTEND=noninteractive"}
}

func pendingRelPkgFiles(format string, pkgs []stagedSysPkg, installed map[string]string) []string {
	var out []string
	for _, pkg := range pkgs {
		if cur, ok := installed[pkg.Name]; ok && hasInstalledSameOrNewerVersion(format, cur, pkg.Version) {
			continue
		}
		out = append(out, "./"+pkg.SafeFile)
	}
	return out
}

func rpmAssumenoPassed(res sysPkgCmdResult) bool {
	if res.ExitCode == 0 {
		return true
	}
	if res.ExitCode != 1 {
		return false
	}
	lower := strings.ToLower(res.Output)
	for _, bad := range []string{"\nerror:", "error: ", "\nproblem:", "problem: ", "nothing provides", "requires:", "conflicts with", "conflicting requests"} {
		if strings.Contains(lower, bad) {
			return false
		}
	}
	return strings.Contains(lower, "operation aborted") || strings.Contains(lower, "exiting on user command")
}

func isRPMRepoCacheError(output string) bool {
	lower := strings.ToLower(output)
	for _, marker := range []string{
		"cannot find a valid baseurl",
		"cache-only enabled",
		"failed to synchronize cache",
		"cannot download repomd.xml",
		"there are no enabled repos",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isAptLocalUnsupportedOrCacheError(output string) bool {
	lower := strings.ToLower(output)
	for _, marker := range []string{
		"unable to locate package ./",
		"package lists or status file could not be parsed",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func hasRPMTestConflictOrDepError(output string) bool {
	lower := strings.ToLower(output)
	for _, marker := range []string{
		"failed dependencies",
		"is needed by",
		"conflicts with",
		"installing package ",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func parseAptSimUpgrades(output string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		m := aptSimUpgradeRe.FindStringSubmatch(line)
		if len(m) == 4 {
			pkg := m[1]
			if colon := strings.IndexByte(pkg, ':'); colon > 0 {
				pkg = pkg[:colon]
			}
			out[pkg] = strings.TrimSpace(m[2])
		}
	}
	return out
}

func formatCmdFailure(tool string, res sysPkgCmdResult) error {
	detail := strings.TrimSpace(res.Output)
	if len(detail) > 8192 {
		detail = detail[len(detail)-8192:]
	}
	if detail == "" {
		return fmt.Errorf("%s 离线预检未通过（退出码 %d）", tool, res.ExitCode)
	}
	return fmt.Errorf("%s 离线预检未通过：\n%s", tool, detail)
}

func preferredSysPkgTool(managers []string, format string) string {
	switch format {
	case "rpm":
		if containsStr(managers, "dnf") {
			return "dnf"
		}
		if containsStr(managers, "yum") {
			return "yum"
		}
		return "rpm"
	case "deb":
		if containsStr(managers, "apt-get") {
			return "apt-get"
		}
		return "dpkg"
	default:
		return ""
	}
}

func (m *sysPkgManager) runOfflineDryRun(ctx context.Context, managers []string, format, batchDir string, pkgs []stagedSysPkg, beforeInstalled map[string]string) (tool, preflightOutput string, simOld map[string]string, err error) {
	pending := pendingRelPkgFiles(format, pkgs, beforeInstalled)
	switch format {
	case "rpm":
		if len(pending) == 0 {
			return preferredSysPkgTool(managers, "rpm"), "所有软件包当前已安装同版本或更新版本，无需变更。", nil, nil
		}
		var highMgr string
		if containsStr(managers, "dnf") {
			highMgr = "dnf"
		} else if containsStr(managers, "yum") {
			highMgr = "yum"
		}
		if highMgr != "" {
			args := append([]string{"install", "--assumeno", "--disablerepo=*", "--"}, pending...)
			res, cmdErr := m.host.runCmd(ctx, batchDir, nil, highMgr, args...)
			if cmdErr == nil {
				if rpmAssumenoPassed(res) {
					if containsStr(managers, "rpm") {
						rpmRes, rpmErr := m.host.runCmd(ctx, batchDir, nil, "rpm", append([]string{"-Uvh", "--test", "--"}, pending...)...)
						if rpmErr == nil && rpmRes.ExitCode != 0 && hasRPMTestConflictOrDepError(rpmRes.Output) {
							return "", "", nil, formatCmdFailure("rpm", rpmRes)
						}
					}
					return highMgr, strings.TrimSpace(res.Output), nil, nil
				}
				if !isRPMRepoCacheError(res.Output) {
					return "", "", nil, formatCmdFailure(highMgr, res)
				}
			} else if !containsStr(managers, "rpm") {
				return "", "", nil, fmt.Errorf("执行 %s 预检失败: %w", highMgr, cmdErr)
			}
		}
		// Fallback to rpm -Uvh --test when dnf/yum is absent or its repo cache cannot initialize offline.
		rpmArgs := append([]string{"-Uvh", "--test", "--"}, pending...)
		res, cmdErr := m.host.runCmd(ctx, batchDir, nil, "rpm", rpmArgs...)
		if cmdErr != nil {
			return "", "", nil, fmt.Errorf("执行 rpm 预检失败: %w", cmdErr)
		}
		if res.ExitCode != 0 {
			return "", "", nil, formatCmdFailure("rpm", res)
		}
		return "rpm", strings.TrimSpace(res.Output), nil, nil

	case "deb":
		if len(pending) == 0 {
			return preferredSysPkgTool(managers, "deb"), "所有软件包当前已安装同版本或更新版本，无需变更。", nil, nil
		}
		if containsStr(managers, "apt-get") {
			args := append([]string{"install", "-s", "-y", "--no-download", "-o", "Dir::Etc::sourcelist=/dev/null", "-o", "Dir::Etc::sourceparts=-", "--"}, pending...)
			res, cmdErr := m.host.runCmd(ctx, batchDir, debEnv(), "apt-get", args...)
			if cmdErr == nil {
				if res.ExitCode == 0 {
					return "apt-get", strings.TrimSpace(res.Output), parseAptSimUpgrades(res.Output), nil
				}
				if !isAptLocalUnsupportedOrCacheError(res.Output) {
					return "", "", nil, formatCmdFailure("apt-get", res)
				}
			} else if !containsStr(managers, "dpkg") {
				return "", "", nil, fmt.Errorf("执行 apt-get 预检失败: %w", cmdErr)
			}
		}
		dpkgArgs := append([]string{"--dry-run", "-i", "--"}, pending...)
		res, cmdErr := m.host.runCmd(ctx, batchDir, debEnv(), "dpkg", dpkgArgs...)
		if cmdErr != nil {
			return "", "", nil, fmt.Errorf("执行 dpkg 预检失败: %w", cmdErr)
		}
		if res.ExitCode != 0 {
			return "", "", nil, formatCmdFailure("dpkg", res)
		}
		return "dpkg", strings.TrimSpace(res.Output), nil, nil
	}
	return "", "", nil, fmt.Errorf("不支持的包格式 %q", format)
}

var (
	corePkgExact = map[string]bool{
		"libc-bin": true,
		"udev":     true,
		"pam":      true,
		"bash":     true,
	}
	corePkgPrefixes = []string{
		"glibc",
		"libc6",
		"openssl",
		"libssl",
		"systemd",
		"libudev",
		"kernel",
		"linux-image",
		"libpam",
		"dbus",
		"zlib",
		"libgcc",
		"libstdc++",
		"rpm",
		"dpkg",
		"apt",
		"dnf",
		"yum",
		"openssh",
	}
)

func isCoreSystemPackage(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if corePkgExact[lower] {
		return true
	}
	for _, prefix := range corePkgPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func (m *sysPkgManager) Install(p proto.SystemPkgInstallPayload) (*proto.SystemPkgBatchView, error) {
	if strings.TrimSpace(p.BatchID) == "" {
		return nil, errors.New("缺少预检批次标识 batch_id")
	}
	info := m.probeHost()
	if !info.Supported {
		return nil, errors.New(info.Reason)
	}

	var staleDir string
	m.mu.Lock()
	if m.busy {
		m.mu.Unlock()
		return nil, errors.New("正在进行系统包预检，请稍候")
	}
	if m.current != nil && m.current.view.State == sysPkgStateInstalling {
		m.mu.Unlock()
		return nil, errors.New("系统包正在安装中，请勿重复提交")
	}
	now := m.host.now()
	if staleDir = m.expirePreflightLocked(now); staleDir != "" {
		m.mu.Unlock()
		_ = os.RemoveAll(staleDir)
		return nil, errors.New("预检结果已过期，请重新上传预检")
	}
	if m.current == nil || m.current.view.State != sysPkgStatePreflightReady || m.current.view.BatchID != p.BatchID {
		m.mu.Unlock()
		return nil, errors.New("预检批次不存在或已失效，请重新上传预检")
	}

	batch := m.current
	if st, err := os.Stat(batch.dir); err != nil || !st.IsDir() {
		staleDir = m.dropCurrentPreflightLocked()
		m.mu.Unlock()
		if staleDir != "" {
			_ = os.RemoveAll(staleDir)
		}
		return nil, errors.New("预检临时包目录已不存在，请重新上传预检")
	}

	if batch.expireTimer != nil {
		batch.expireTimer.Stop()
		batch.expireTimer = nil
	}
	batch.stream = newSysPkgStream(m.streamMaxBytes)
	batch.view.State = sysPkgStateInstalling
	batch.view.StartedAt = now.Format(time.RFC3339)
	batch.view.ExpiresAt = ""
	batch.view.Error = ""
	batch.view.OutputOffset = 0

	persisted := persistedSysPkgState{Batch: *cloneBatchView(batch.view)}
	out := cloneBatchView(batch.view)
	m.mu.Unlock()

	m.persistState(persisted)
	go m.runInstall(batch)
	return out, nil
}

func buildInstallCommand(tool string, pkgs []stagedSysPkg, beforeInstalled map[string]string) (name string, args []string, env []string, noopMsg string) {
	format := "rpm"
	if tool == "apt-get" || tool == "dpkg" {
		format = "deb"
	}
	pending := pendingRelPkgFiles(format, pkgs, beforeInstalled)
	if len(pending) == 0 {
		return "", nil, nil, "所有软件包当前已安装同版本或更新版本，无需执行变更。\n"
	}
	switch tool {
	case "dnf":
		return "dnf", append([]string{"install", "-y", "--disablerepo=*", "--"}, pending...), nil, ""
	case "yum":
		return "yum", append([]string{"install", "-y", "--disablerepo=*", "--"}, pending...), nil, ""
	case "rpm":
		return "rpm", append([]string{"-Uvh", "--"}, pending...), nil, ""
	case "apt-get":
		return "apt-get", append([]string{
			"install", "-y", "--no-download",
			"-o", "Dir::Etc::sourcelist=/dev/null",
			"-o", "Dir::Etc::sourceparts=-",
			"-o", "Dpkg::Options::=--force-confdef",
			"-o", "Dpkg::Options::=--force-confold",
			"--",
		}, pending...), debEnv(), ""
	case "dpkg":
		return "dpkg", append([]string{"-i", "--force-confdef", "--force-confold", "--"}, pending...), debEnv(), ""
	default:
		return tool, pending, nil, ""
	}
}

func (m *sysPkgManager) runInstall(batch *sysPkgBatch) {
	ctx, cancel := context.WithTimeout(context.Background(), m.installTimeout)
	defer cancel()

	cmdName, cmdArgs, cmdEnv, noopMsg := buildInstallCommand(batch.view.Tool, batch.pkgs, batch.beforeInstalled)
	exitCode := 0
	var installErr error
	if noopMsg != "" {
		_, _ = batch.stream.Write([]byte(noopMsg))
	} else {
		header := fmt.Sprintf("$ %s %s\n", cmdName, strings.Join(cmdArgs, " "))
		_, _ = batch.stream.Write([]byte(header))
		exitCode, installErr = m.host.streamCmd(ctx, batch.dir, cmdEnv, batch.stream, cmdName, cmdArgs...)
		if exitCode != 0 && ctx.Err() == nil {
			outText := batch.stream.snapshot()
			if (batch.view.Tool == "dnf" || batch.view.Tool == "yum") && isRPMRepoCacheError(outText) && m.canFallbackTool("rpm") {
				fbName, fbArgs, fbEnv, fbNoop := buildInstallCommand("rpm", batch.pkgs, batch.beforeInstalled)
				_, _ = batch.stream.Write([]byte("\n[JarPilot] 检测到离线仓库元数据不可用，回退使用 rpm -Uvh 安装...\n"))
				batch.muSetTool(m, "rpm")
				if fbNoop != "" {
					_, _ = batch.stream.Write([]byte(fbNoop))
					exitCode, installErr = 0, nil
				} else {
					_, _ = batch.stream.Write([]byte(fmt.Sprintf("$ %s %s\n", fbName, strings.Join(fbArgs, " "))))
					exitCode, installErr = m.host.streamCmd(ctx, batch.dir, fbEnv, batch.stream, fbName, fbArgs...)
				}
			} else if batch.view.Tool == "apt-get" && isAptLocalUnsupportedOrCacheError(outText) && m.canFallbackTool("dpkg") {
				fbName, fbArgs, fbEnv, fbNoop := buildInstallCommand("dpkg", batch.pkgs, batch.beforeInstalled)
				_, _ = batch.stream.Write([]byte("\n[JarPilot] 检测到 apt 本地包模式不可用，回退使用 dpkg -i 安装...\n"))
				batch.muSetTool(m, "dpkg")
				if fbNoop != "" {
					_, _ = batch.stream.Write([]byte(fbNoop))
					exitCode, installErr = 0, nil
				} else {
					_, _ = batch.stream.Write([]byte(fmt.Sprintf("$ %s %s\n", fbName, strings.Join(fbArgs, " "))))
					exitCode, installErr = m.host.streamCmd(ctx, batch.dir, fbEnv, batch.stream, fbName, fbArgs...)
				}
			}
		}
	}

	// Collect actual changed packages and executables even on partial failure.
	changed, executables := m.collectPostInstallChanges(batch)

	// Always remove the extracted package directory before marking the batch done.
	if batch.dir != "" {
		_ = os.RemoveAll(batch.dir)
	}

	finalState := sysPkgStateSucceeded
	errMsg := ""
	if installErr != nil || exitCode != 0 {
		finalState = sysPkgStateFailed
		if installErr != nil {
			errMsg = installErr.Error()
		} else {
			errMsg = fmt.Sprintf("安装退出码 %d", exitCode)
		}
	}

	finishedAt := m.host.now().Format(time.RFC3339)
	finalOffset := batch.stream.totalOffset()

	m.mu.Lock()
	batch.exitCode = exitCode
	batch.view.State = finalState
	batch.view.Error = errMsg
	batch.view.FinishedAt = finishedAt
	batch.view.ChangedPackages = changed
	batch.view.Executables = executables
	batch.view.OutputOffset = finalOffset
	persisted := persistedSysPkgState{
		Batch:    *cloneBatchView(batch.view),
		ExitCode: exitCode,
	}
	m.lastFinished = &persisted
	m.mu.Unlock()

	m.persistState(persisted)
	batch.stream.finish(exitCode, errMsg)
}

func (m *sysPkgManager) canFallbackTool(name string) bool {
	if m.host.lookPath == nil {
		return false
	}
	_, err := m.host.lookPath(name)
	return err == nil
}

func (b *sysPkgBatch) muSetTool(m *sysPkgManager, tool string) {
	m.mu.Lock()
	b.view.Tool = tool
	m.mu.Unlock()
}

func (m *sysPkgManager) collectPostInstallChanges(batch *sysPkgBatch) ([]proto.SystemPkgItem, []string) {
	pkgNames := make([]string, len(batch.pkgs))
	for i, pkg := range batch.pkgs {
		pkgNames[i] = pkg.Name
	}
	qCtx, qCancel := context.WithTimeout(context.Background(), sysPkgQueryCmdTimeout)
	afterInstalled, err := m.queryInstalledVersions(qCtx, batch.view.Format, pkgNames)
	qCancel()
	if err != nil {
		return nil, nil
	}

	var changed []proto.SystemPkgItem
	var changedNames []string
	for _, pkg := range batch.pkgs {
		afterVer, ok := afterInstalled[pkg.Name]
		if !ok {
			continue
		}
		beforeVer := batch.beforeInstalled[pkg.Name]
		if afterVer != beforeVer {
			changed = append(changed, proto.SystemPkgItem{
				Name:           pkg.Name,
				Version:        afterVer,
				Arch:           pkg.Arch,
				CurrentVersion: beforeVer,
				File:           pkg.OrigFile,
				Core:           isCoreSystemPackage(pkg.Name),
			})
			changedNames = append(changedNames, pkg.Name)
		}
	}
	if len(changedNames) == 0 {
		return changed, nil
	}
	executables := m.scanChangedExecutables(batch.view.Format, changedNames)
	return changed, executables
}

func (m *sysPkgManager) scanChangedExecutables(format string, pkgNames []string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), sysPkgQueryCmdTimeout)
	defer cancel()

	var res sysPkgCmdResult
	var err error
	switch format {
	case "rpm":
		res, err = m.host.runCmd(ctx, "", nil, "rpm", append([]string{"-ql", "--"}, pkgNames...)...)
	case "deb":
		res, err = m.host.runCmd(ctx, "", debEnv(), "dpkg", append([]string{"-L", "--"}, pkgNames...)...)
	default:
		return nil
	}
	if err != nil && res.Output == "" {
		return nil
	}

	type candidate struct {
		path string
		prio int
	}
	seen := map[string]bool{}
	var candidates []candidate
	for _, rawLine := range strings.Split(res.Output, "\n") {
		p := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(p, "/") || p == "/" || seen[p] {
			continue
		}
		if isNonProgramPath(p) {
			continue
		}
		seen[p] = true
		info, statErr := m.host.statFile(p)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			continue
		}
		candidates = append(candidates, candidate{path: p, prio: executablePriority(p)})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].prio != candidates[j].prio {
			return candidates[i].prio < candidates[j].prio
		}
		return candidates[i].path < candidates[j].path
	})
	if len(candidates) > sysPkgMaxExecutables {
		candidates = candidates[:sysPkgMaxExecutables]
	}
	out := make([]string, len(candidates))
	for i, c := range candidates {
		out[i] = c.path
	}
	return out
}

func isNonProgramPath(p string) bool {
	base := path.Base(p)
	lowerBase := strings.ToLower(base)
	if strings.HasSuffix(lowerBase, ".so") || strings.Contains(lowerBase, ".so.") || strings.HasSuffix(lowerBase, ".a") || strings.HasSuffix(lowerBase, ".la") {
		return true
	}
	for _, ignorePrefix := range []string{"/usr/share/doc/", "/usr/share/man/", "/usr/share/licenses/", "/usr/lib/debug/", "/etc/"} {
		if strings.HasPrefix(p, ignorePrefix) {
			return true
		}
	}
	return false
}

var featuredExecutables = map[string]bool{
	"google-chrome":        true,
	"google-chrome-stable": true,
	"chromium":             true,
	"chromium-browser":     true,
	"chrome":               true,
	"msedge":               true,
	"microsoft-edge":       true,
	"firefox":              true,
	"wkhtmltopdf":          true,
	"libreoffice":          true,
	"soffice":              true,
	"ffmpeg":               true,
}

func executablePriority(p string) int {
	base := strings.ToLower(path.Base(p))
	inBinDir := strings.HasPrefix(p, "/usr/bin/") ||
		strings.HasPrefix(p, "/usr/local/bin/") ||
		strings.HasPrefix(p, "/bin/") ||
		strings.HasPrefix(p, "/usr/sbin/") ||
		strings.HasPrefix(p, "/usr/local/sbin/") ||
		strings.HasPrefix(p, "/sbin/")
	inOptDir := strings.HasPrefix(p, "/opt/")

	if featuredExecutables[base] && inBinDir {
		return 0
	}
	if featuredExecutables[base] && inOptDir {
		return 1
	}
	if inBinDir {
		return 2
	}
	if inOptDir || featuredExecutables[base] {
		return 3
	}
	return 4
}

func (m *sysPkgManager) Output(p proto.SystemPkgOutputPayload) (*proto.SystemPkgOutputResult, error) {
	if strings.TrimSpace(p.BatchID) == "" {
		return nil, errors.New("缺少批次标识 batch_id")
	}
	if p.Offset < 0 {
		return nil, errors.New("输出偏移量 offset 无效")
	}

	m.mu.Lock()
	var batch *sysPkgBatch
	if m.current != nil && m.current.view.BatchID == p.BatchID {
		batch = m.current
	} else if m.lastFinished != nil && m.lastFinished.Batch.BatchID == p.BatchID {
		view := cloneBatchView(m.lastFinished.Batch)
		code := m.lastFinished.ExitCode
		m.mu.Unlock()
		return &proto.SystemPkgOutputResult{
			BatchID:  p.BatchID,
			State:    view.State,
			Offset:   p.Offset,
			Done:     true,
			ExitCode: code,
			Error:    view.Error,
			Batch:    view,
		}, nil
	}
	if batch == nil {
		m.mu.Unlock()
		return nil, errors.New("系统包安装批次不存在")
	}
	stream := batch.stream
	if stream == nil {
		// Restored finished batch or preflight_ready batch without an active stream.
		view := cloneBatchView(batch.view)
		done := view.State == sysPkgStateSucceeded || view.State == sysPkgStateFailed
		code := batch.exitCode
		m.mu.Unlock()
		return &proto.SystemPkgOutputResult{
			BatchID:  p.BatchID,
			State:    view.State,
			Offset:   p.Offset,
			Done:     done,
			ExitCode: code,
			Error:    view.Error,
			Batch:    view,
		}, nil
	}
	m.mu.Unlock()

	wait := time.Duration(p.WaitMS) * time.Millisecond
	if wait < 0 {
		wait = 0
	}
	data, nextOffset, truncated, done, exitCode, errMsg := stream.read(p.Offset, wait)

	m.mu.Lock()
	state := batch.view.State
	var batchView *proto.SystemPkgBatchView
	if done {
		batchView = cloneBatchView(batch.view)
	}
	m.mu.Unlock()

	return &proto.SystemPkgOutputResult{
		BatchID:   p.BatchID,
		State:     state,
		Data:      data,
		Offset:    nextOffset,
		Truncated: truncated,
		Done:      done,
		ExitCode:  exitCode,
		Error:     errMsg,
		Batch:     batchView,
	}, nil
}
