package agent

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
	"jarpilot/internal/sysinfo"
)

const (
	// The ballast is one file with this header, alone in a directory of this
	// name. Nothing else is ever written, shortened or deleted.
	ballastDirName  = ".jp_res_cache"
	ballastFileName = "ballast.dat"
	ballastMagic    = "JPRESBALLAST1\n"

	diskTuneInterval   = 10 * time.Second
	diskTuneReserve    = 2 << 30
	diskTuneChunk      = 4 << 20
	diskTunePrealloc   = 1 << 30
	diskTuneSyncEvery  = 16 // chunks
	diskTuneStopWait   = 20 * time.Second
	diskTuneMinBallast = 1 << 20
)

var (
	errBallastGone            = errors.New("占位目录不存在")
	errPreallocateUnsupported = errors.New("文件系统不支持预分配")
	errBallastNoAllocation    = errors.New("文件系统未实际分配磁盘空间")
)

func ballastFile(dir string) string { return filepath.Join(dir, ballastFileName) }

// diskTopUp returns how large the ballast should be. used and available follow
// df; together they are what the target refers to.
func diskTopUp(percent float64, total, used, available, held, minReserve uint64) uint64 {
	reserve := total / 10
	if reserve < minReserve {
		reserve = minReserve
	}
	capacity := used + available
	if capacity <= reserve {
		return 0
	}
	if percent > proto.ResourceTuneMaxPercent {
		percent = proto.ResourceTuneMaxPercent
	}
	limit := uint64(float64(capacity) * percent / 100)
	if most := capacity - reserve; limit > most {
		limit = most
	}
	other := uint64(0)
	if used > held {
		other = used - held
	}
	if other >= limit {
		return 0
	}
	return limit - other
}

type diskTuner struct {
	manifest ballastManifest

	// Replaced in tests.
	usage               func(path string) (sysinfo.MountUsage, bool)
	mountOf             func(path string) (string, error)
	preallocate         func(f *os.File, offset, length int64) error
	allocated           func(f *os.File) (uint64, error)
	minDiskReserveBytes uint64
	interval            time.Duration
	stopWait            time.Duration

	mu       sync.Mutex
	setting  proto.ResourceTuneDisk
	stop     chan struct{}
	done     chan struct{}
	wake     chan struct{}
	draining map[string]struct{}
	mount    string
	held     uint64
	busy     bool
	err      string
}

func newDiskTuner(manifest string) *diskTuner {
	return &diskTuner{
		manifest: ballastManifest{path: manifest},
		usage:    sysinfo.PathUsage,
		mountOf: func(path string) (string, error) {
			return resourceDiskMount(path, sysinfo.LocalMounts())
		},
		preallocate:         preallocateBallast,
		allocated:           allocatedSize,
		minDiskReserveBytes: diskTuneReserve,
		interval:            diskTuneInterval,
		stopWait:            diskTuneStopWait,
		draining:            make(map[string]struct{}),
	}
}

// checkPath accepts an existing directory on a local disk partition, written
// without symbolic links, so that the ballast is where the user thinks it is.
func (d *diskTuner) checkPath(path string) (string, error) {
	path = resourceMountPath(strings.TrimSpace(path))
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("硬盘路径必须是目标机器上的绝对路径")
	}
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("硬盘路径 %s 不存在", path)
		}
		return "", fmt.Errorf("无法访问硬盘路径 %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("硬盘路径 %s 是符号链接，请选择真实目录", path)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("硬盘路径 %s 不是目录", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("无法访问硬盘路径 %s: %w", path, err)
	}
	if !samePath(real, path) {
		return "", fmt.Errorf("硬盘路径 %s 经过符号链接，请改用 %s", path, real)
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ballastDirName {
			return "", fmt.Errorf("硬盘路径不能在占位目录内")
		}
	}
	if _, err := d.mountOf(path); err != nil {
		return "", err
	}
	return path, nil
}

func (d *diskTuner) isDrainingLocked(dir string) bool {
	if _, ok := d.draining[dir]; ok {
		return true
	}
	for k := range d.draining {
		if samePath(k, dir) {
			return true
		}
	}
	return false
}

func (d *diskTuner) activeOrDraining(dir string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stop != nil && samePath(dir, filepath.Join(d.setting.Path, ballastDirName)) {
		return true
	}
	return d.isDrainingLocked(dir)
}

func (d *diskTuner) currentSetting() proto.ResourceTuneDisk {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stop == nil {
		return proto.ResourceTuneDisk{}
	}
	return d.setting
}

func (d *diskTuner) fileAllocated(f *os.File) (uint64, error) {
	if d.allocated != nil {
		return d.allocated(f)
	}
	return allocatedSize(f)
}

// set is called by one goroutine at a time, with a path checkPath returned.
// The directory is created before it returns, so that a partition the Agent
// may not write to is reported at once; filling it goes on in the background.
func (d *diskTuner) set(s proto.ResourceTuneDisk) error {
	d.mu.Lock()
	running, alive := d.stop != nil, false
	if running {
		select {
		case <-d.done: // gave up because the mount changed
		default:
			alive = true
		}
	}
	if alive && s.Enabled && samePath(d.setting.Path, s.Path) {
		d.setting, d.err = s, ""
		select {
		case d.wake <- struct{}{}:
		default:
		}
		d.mu.Unlock()
		return nil
	}
	if s.Enabled && d.isDrainingLocked(filepath.Join(s.Path, ballastDirName)) {
		d.mu.Unlock()
		return fmt.Errorf("上一次磁盘占位仍在等待系统写入结束，请稍后再试")
	}
	d.mu.Unlock()
	if running {
		if err := d.halt(); err != nil {
			return err
		}
	}
	if !s.Enabled {
		return nil
	}
	dir := filepath.Join(s.Path, ballastDirName)
	d.mu.Lock()
	draining := d.isDrainingLocked(dir)
	d.mu.Unlock()
	if draining {
		return fmt.Errorf("上一次磁盘占位仍在等待系统写入结束，请稍后再试")
	}
	mount, err := d.mountOf(s.Path)
	if err != nil {
		return err
	}
	if err := d.create(dir, mount); err != nil {
		return err
	}
	stop, done, wake := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	d.mu.Lock()
	d.setting, d.held, d.busy, d.err = s, 0, false, ""
	d.stop, d.done, d.wake, d.mount = stop, done, wake, mount
	go d.run(stop, done, wake, dir, mount)
	d.mu.Unlock()
	return nil
}

// halt stops the controller and deletes the ballast.
func (d *diskTuner) halt() error {
	d.mu.Lock()
	stop, done, dir, mount := d.stop, d.done, filepath.Join(d.setting.Path, ballastDirName), d.mount
	wait := d.stopWait
	d.stop = nil
	d.setting = proto.ResourceTuneDisk{}
	d.mu.Unlock()
	if wait <= 0 {
		wait = diskTuneStopWait
	}
	close(stop)
	clean := func(draining bool) error {
		err := d.remove(dir, mount)
		d.mu.Lock()
		if draining {
			delete(d.draining, dir)
		}
		if d.stop == nil {
			d.held, d.busy, d.err = 0, false, ""
			if err != nil {
				d.err = err.Error()
			}
		}
		d.mu.Unlock()
		return err
	}
	select {
	case <-done:
		return clean(false)
	case <-time.After(wait):
		// A write is stuck in the system. The manifest still names the
		// directory, in case the Agent ends before this does.
		d.mu.Lock()
		if d.draining == nil {
			d.draining = make(map[string]struct{})
		}
		d.draining[dir] = struct{}{}
		d.mu.Unlock()
		go func() {
			<-done
			if err := clean(true); err != nil {
				log.Printf("清理临时占用失败: %v", err)
			}
		}()
		return fmt.Errorf("磁盘写入尚未返回，占位文件将在写入结束后自动删除")
	}
}

func (d *diskTuner) latest() (held uint64, busy bool, err string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.held, d.busy, d.err
}

func (d *diskTuner) report(stop <-chan struct{}, held uint64, busy bool) {
	d.mu.Lock()
	if d.stop == stop {
		d.held, d.busy = held, busy
	}
	d.mu.Unlock()
}

func (d *diskTuner) fail(stop <-chan struct{}, err error) {
	d.mu.Lock()
	if d.stop == stop {
		d.err = ""
		if err != nil {
			d.err = err.Error()
		}
	}
	d.mu.Unlock()
}

func (d *diskTuner) run(stop, done, wake chan struct{}, dir, mount string) {
	defer close(done)
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	root := filepath.Dir(dir)
	volume, volumeOK := resourceVolumeID(root)
	for {
		// After an unmount the same path is a directory of another partition.
		if id, ok := resourceVolumeID(root); ok != volumeOK || id != volume {
			d.report(stop, 0, false)
			d.fail(stop, fmt.Errorf("%s 的挂载已变化，已停止占位", root))
			return
		}
		held, err := d.balance(stop, dir, mount)
		d.report(stop, held, false)
		d.fail(stop, err)
		select {
		case <-stop:
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

// want measures the partition and returns the size the ballast should have.
func (d *diskTuner) want(stop <-chan struct{}, dir string, held uint64) (uint64, sysinfo.MountUsage, error) {
	root := filepath.Dir(dir)
	u, ok := d.usage(root)
	if !ok {
		return 0, u, fmt.Errorf("无法读取 %s 的空间，已停止占位", root)
	}
	d.mu.Lock()
	percent := d.setting.TargetPercent
	enabled := d.stop == stop && d.setting.Enabled
	d.mu.Unlock()
	if !enabled {
		return 0, u, nil
	}
	want := diskTopUp(percent, u.Total, u.Used, u.Available, held, d.minDiskReserveBytes)
	if want < diskTuneMinBallast {
		want = 0
	}
	return want, u, nil
}

// balance brings the ballast to the wanted size once and returns its size. The
// file is closed in between: an open file would keep the disk from being
// unmounted.
func (d *diskTuner) balance(stop <-chan struct{}, dir, mount string) (uint64, error) {
	select {
	case <-stop:
		return 0, nil
	default:
	}
	f, held, err := openBallast(dir)
	if err != nil && !errors.Is(err, errBallastGone) {
		return 0, err
	}
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	want, u, err := d.want(stop, dir, held)
	if err != nil {
		return held, err
	}
	if want == 0 {
		select {
		case <-stop:
			return held, nil
		default:
		}
		if f == nil {
			return 0, nil
		}
		f.Close() // Windows does not delete an open file
		f = nil
		if err := d.remove(dir, mount); err != nil {
			return held, err
		}
		return 0, nil
	}
	if f != nil && held > want {
		if err := f.Truncate(int64(want)); err != nil {
			return held, fmt.Errorf("缩小占位文件失败: %w", err)
		}
		return d.fileAllocated(f)
	}
	// Do not chase every log line other programs write or delete.
	if slack := (u.Used + u.Available) / 500; f != nil && held > diskTuneMinBallast && want-held < slack {
		return held, nil
	}
	if f == nil {
		if err := d.create(dir, mount); err != nil {
			return 0, err
		}
		if f, held, err = openBallast(dir); err != nil {
			return 0, err
		}
	}
	return d.grow(stop, f, dir, held)
}

// grow adds to the file until it has the wanted size, measuring again before
// every step: other programs may need the space by then.
func (d *diskTuner) grow(stop <-chan struct{}, f *os.File, dir string, held uint64) (uint64, error) {
	reserve := d.preallocate != nil
	var buffer []byte
	var rest time.Duration
	syncedHeld := held
	var syncedOffset int64 = -1
	var syncedBytes int64
	for chunks := 0; ; {
		select {
		case <-stop:
			return held, nil
		default:
		}
		want, _, err := d.want(stop, dir, held)
		if err != nil || want <= held {
			return held, err
		}
		d.report(stop, held, true)
		info, err := f.Stat()
		if err != nil {
			return held, err
		}
		offset, missing := info.Size(), int64(want-held)
		if reserve {
			length := missing
			if length > diskTunePrealloc {
				length = diskTunePrealloc
			}
			err := d.preallocate(f, offset, length)
			if err == nil {
				grown, statErr := d.fileAllocated(f)
				if statErr != nil {
					return held, statErr
				}
				if grown >= held+uint64(length)/2 {
					held = grown
					continue
				}
				// Some filesystems (ZFS) agree without reserving anything.
				err = errPreallocateUnsupported
			}
			if truncateErr := f.Truncate(offset); truncateErr != nil {
				return held, truncateErr
			}
			if !errors.Is(err, errPreallocateUnsupported) {
				return held, ballastWriteError(err)
			}
			reserve = false
			continue
		}
		if buffer == nil {
			buffer = make([]byte, diskTuneChunk)
			rand.New(rand.NewSource(time.Now().UnixNano())).Read(buffer)
		}
		length := int64(len(buffer))
		if length > missing {
			length = missing
		}
		// Unlike contents keep deduplication from folding the blocks.
		for i := 0; i+8 <= len(buffer); i += 4096 {
			binary.LittleEndian.PutUint64(buffer[i:], uint64(offset)+uint64(i)|1)
		}
		if syncedOffset < 0 {
			syncedHeld, syncedOffset = held, offset
		}
		began := time.Now()
		synced := false
		if _, err = f.WriteAt(buffer[:length], offset); err == nil {
			syncedBytes += length
			if chunks++; chunks%diskTuneSyncEvery == 0 || length == missing {
				err = f.Sync()
				synced = true
			}
		}
		if err != nil {
			_ = f.Truncate(offset)
			return held, ballastWriteError(err)
		}
		nextHeld, err := d.fileAllocated(f)
		if err != nil {
			return held, err
		}
		if synced {
			if nextHeld > syncedHeld {
				syncedHeld, syncedOffset, syncedBytes = nextHeld, offset+length, 0
			} else if syncedBytes >= diskTuneMinBallast {
				_ = f.Truncate(syncedOffset)
				return nextHeld, ballastWriteError(errBallastNoAllocation)
			}
		}
		held = nextHeld
		// Leave the disk to others for as long as this kept it busy.
		if rest = time.Since(began); rest > 5*time.Second {
			rest = 5 * time.Second
		}
		select {
		case <-stop:
			return held, nil
		case <-time.After(rest):
		}
	}
}

func ballastWriteError(err error) error {
	return fmt.Errorf("写入占位文件失败，已停止增长: %w", err)
}

// create makes an empty ballast, after noting it in the manifest: whatever
// happens from then on, the next start knows where to look.
func (d *diskTuner) create(dir, mount string) error {
	switch err := removeBallast(dir); {
	case err == nil || errors.Is(err, errBallastGone):
	default:
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%s 内有其他文件，不能用于占位", dir)
	}
	if err := d.manifest.add(ballastEntry{Dir: dir, Mount: mount}); err != nil {
		return fmt.Errorf("无法记录占位文件，未开始占位: %w", err)
	}
	fail := func(err error) error {
		if cleanErr := d.remove(dir, mount); cleanErr != nil {
			log.Printf("清理临时占用失败: %v", cleanErr)
		}
		return fmt.Errorf("无法在 %s 创建占位文件: %w", filepath.Dir(dir), err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fail(err)
	}
	hideBallastDir(dir)
	f, err := os.OpenFile(ballastFile(dir), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	defer f.Close()
	if _, err := f.WriteString(ballastMagic); err != nil {
		f.Close()
		return fail(err)
	}
	// The header is what allows the file to be deleted after a power failure.
	if err := f.Sync(); err != nil {
		f.Close()
		return fail(err)
	}
	return nil
}

// remove deletes a ballast and forgets it, unless its partition is not mounted
// now: the manifest then keeps it for later.
func (d *diskTuner) remove(dir, mount string) error {
	if err := removeBallast(dir); errors.Is(err, errBallastGone) {
		if now, err := d.mountOf(mount); err != nil || !samePath(now, mount) {
			return nil
		}
	} else if err != nil {
		return err
	}
	return d.manifest.drop(dir)
}

// recover deletes every ballast in the manifest and returns how many are still
// to be dealt with because their partition is not mounted or refused.
func (d *diskTuner) recover() int {
	entries, err := d.manifest.load()
	if err != nil {
		log.Printf("读取临时占用清单失败: %v", err)
		return 0
	}
	for _, entry := range entries {
		if d.activeOrDraining(entry.Dir) {
			continue
		}
		if err := d.remove(entry.Dir, entry.Mount); err != nil {
			log.Printf("清理上次运行遗留的临时占用失败: %v", err)
		}
	}
	entries, _ = d.manifest.load()
	left := 0
	for _, entry := range entries {
		if !d.activeOrDraining(entry.Dir) {
			left++
		}
	}
	return left
}

// checkBallast makes sure dir is a ballast directory of the Agent and returns
// its file, or nil when there is none.
func checkBallast(dir string) (os.FileInfo, error) {
	if !filepath.IsAbs(dir) || filepath.Base(dir) != ballastDirName {
		return nil, fmt.Errorf("%s 不是占位目录", dir)
	}
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, errBallastGone
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s 不是由 Agent 创建的目录", dir)
	}
	file := ballastFile(dir)
	info, err = os.Lstat(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是普通文件", file)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Between the two checks it must not have been replaced.
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, info) {
		return nil, fmt.Errorf("%s 已被替换", file)
	}
	// Shorter than the header: the Agent was interrupted while writing it, so
	// whatever is there must still be a prefix of the header.
	if size := opened.Size(); size > 0 {
		n := len(ballastMagic)
		if size < int64(n) {
			n = int(size)
		}
		header := make([]byte, n)
		if _, err := io.ReadFull(f, header); err != nil {
			return nil, err
		}
		if string(header) != ballastMagic[:n] {
			return nil, fmt.Errorf("%s 不是由 Agent 创建的文件", file)
		}
	}
	return opened, nil
}

// openBallast opens the file for resizing. Without one it returns
// errBallastGone.
func openBallast(dir string) (*os.File, uint64, error) {
	info, err := checkBallast(dir)
	if err != nil {
		return nil, 0, err
	}
	if info == nil {
		return nil, 0, errBallastGone
	}
	f, err := os.OpenFile(ballastFile(dir), os.O_WRONLY, 0)
	if err != nil {
		return nil, 0, err
	}
	opened, err := f.Stat()
	if err == nil && !os.SameFile(opened, info) {
		err = fmt.Errorf("%s 已被替换", ballastFile(dir))
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, fileAllocation(opened), nil
}

// removeBallast deletes the file and its directory. Files of others in the
// directory stay, and the directory with them.
func removeBallast(dir string) error {
	info, err := checkBallast(dir)
	if err != nil {
		return err
	}
	if info != nil {
		if err := os.Remove(ballastFile(dir)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) > 0 {
			return nil
		}
		return err
	}
	return nil
}

func allocatedSize(f *os.File) (uint64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return fileAllocation(info), nil
}

// ballastManifest lists the directories that may hold a ballast. It is only
// ever used to delete them.
type ballastManifest struct {
	path string
	mu   sync.Mutex
}

type ballastEntry struct {
	Dir string `json:"dir"`
	// Mount is the partition's mount point, to tell a ballast that is gone
	// from one whose disk is not mounted.
	Mount string `json:"mount"`
}

type ballastManifestFile struct {
	Version int            `json:"version"`
	Entries []ballastEntry `json:"entries"`
}

func (m *ballastManifest) load() ([]ballastEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadLocked()
}

func (m *ballastManifest) loadLocked() ([]ballastEntry, error) {
	data, err := os.ReadFile(m.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var file ballastManifestFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", m.path, err)
	}
	return file.Entries, nil
}

func (m *ballastManifest) add(entry ballastEntry) error {
	return m.update(entry.Dir, &entry)
}

func (m *ballastManifest) drop(dir string) error { return m.update(dir, nil) }

func (m *ballastManifest) update(dir string, entry *ballastEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := m.loadLocked()
	if err != nil {
		// Damaged: what it listed is lost, but new ballast must be noted.
		log.Printf("临时占用清单已损坏，重新建立: %v", err)
		entries = nil
	}
	kept := entries[:0]
	for _, old := range entries {
		if old.Dir != dir {
			kept = append(kept, old)
		}
	}
	if entry != nil {
		kept = append(kept, *entry)
	}
	if len(kept) == 0 {
		if err := os.Remove(m.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Dir < kept[j].Dir })
	data, err := json.Marshal(ballastManifestFile{Version: 1, Entries: kept})
	if err != nil {
		return err
	}
	return securefile.WriteFile(m.path, append(data, '\n'))
}
