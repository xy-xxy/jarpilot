package agent

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
)

// Resource usage targets: the Agent raises the machine's CPU, memory or disk
// usage to what the super administrator asked for. Every controller measures
// what the machine's own work uses, adds only the difference to the target and
// gives way as soon as that work grows. Nothing is restored after a restart.

const (
	resourceTuneStopTimeout    = 10 * time.Second
	resourceTuneUpgradeTimeout = 5 * time.Second

	ballastRetryInterval = 30 * time.Second
	ballastRetries       = 20
)

type resourceTuner struct {
	// opMu serializes changes, which may wait for a controller to stop; mu
	// guards what status reads, so that reading never waits for a change.
	opMu     sync.Mutex
	stopped  bool
	timer    *time.Timer
	closing  chan struct{}
	retrying bool

	mu       sync.Mutex
	setting  proto.ResourceTunePayload
	deadline time.Time

	cpu   *cpuTuner
	mem   *memTuner
	disk  *diskTuner
	meter cpuMeter // for status while the CPU controller is off
}

func newResourceTuner(paths Paths) *resourceTuner {
	return &resourceTuner{
		closing: make(chan struct{}),
		cpu:     newCPUTuner(),
		mem:     newMemTuner(),
		disk:    newDiskTuner(filepath.Join(paths.Base, "resource_ballast_cleanup.json")),
	}
}

// apply replaces the whole setting.
func (t *resourceTuner) apply(p proto.ResourceTunePayload) error {
	p, err := proto.NormalizeResourceTune(p)
	if err != nil {
		return err
	}
	t.opMu.Lock()
	defer t.opMu.Unlock()
	if t.stopped {
		return fmt.Errorf("Agent 正在停止，不能调整资源占用")
	}
	if p.Disk.Enabled {
		// Refused before anything changes.
		if p.Disk.Path, err = t.disk.checkPath(p.Disk.Path); err != nil {
			return err
		}
	}
	err = t.applyLocked(p)
	t.recoverLocked()
	return err
}

func (t *resourceTuner) applyLocked(p proto.ResourceTunePayload) error {
	var diskErr error
	if p.Disk.Enabled {
		if diskErr = t.disk.set(p.Disk); diskErr != nil {
			curDisk := t.disk.currentSetting()
			t.mu.Lock()
			t.setting.Disk = curDisk
			active := t.setting.CPU.Enabled || t.setting.Memory.Enabled || t.setting.Disk.Enabled
			if !active {
				t.setting.DurationMinutes = 0
				t.deadline = time.Time{}
			}
			t.mu.Unlock()
			if !active && t.timer != nil {
				t.timer.Stop()
				t.timer = nil
			}
			return diskErr
		}
	}
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if !p.Disk.Enabled {
		if diskErr = t.disk.set(p.Disk); diskErr != nil {
			p.Disk = proto.ResourceTuneDisk{}
		}
	}
	t.mem.set(p.Memory)
	t.cpu.set(p.CPU)
	deadline := time.Time{}
	if active := p.CPU.Enabled || p.Memory.Enabled || p.Disk.Enabled; active && p.DurationMinutes > 0 {
		duration := time.Duration(p.DurationMinutes) * time.Minute
		deadline = time.Now().Add(duration)
		t.expireAfterLocked(duration)
	} else if !active {
		p.DurationMinutes = 0
	}
	t.mu.Lock()
	t.setting, t.deadline = p, deadline
	t.mu.Unlock()
	return diskErr
}

// expireAfterLocked turns everything off when the time is up, unless the
// setting has been replaced by then. The caller holds opMu.
func (t *resourceTuner) expireAfterLocked(d time.Duration) {
	var timer *time.Timer
	timer = time.AfterFunc(d, func() {
		t.opMu.Lock()
		defer t.opMu.Unlock()
		if t.stopped || t.timer != timer {
			return
		}
		if err := t.applyLocked(proto.ResourceTunePayload{}); err != nil {
			log.Printf("清理临时占用失败: %v", err)
		}
	})
	t.timer = timer
}

// shutdown releases everything for good. It may be called more than once.
func (t *resourceTuner) shutdown() {
	t.opMu.Lock()
	defer t.opMu.Unlock()
	if t.stopped {
		return
	}
	t.stopped = true
	close(t.closing)
	if err := t.applyLocked(proto.ResourceTunePayload{}); err != nil {
		log.Printf("清理临时占用失败，下次启动时重试: %v", err)
	}
}

// stopResourceTune waits at most limit: a blocked disk must not hold up the
// Agent's exit, and the next start cleans up what is left.
func (c *Connector) stopResourceTune(limit time.Duration) {
	if c.resourceTune == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.resourceTune.shutdown()
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

// recoverBallast deletes ballast files left by an Agent that was killed or
// lost power. A partition that is not mounted yet is retried for a while.
func (t *resourceTuner) recoverBallast() {
	t.opMu.Lock()
	defer t.opMu.Unlock()
	t.recoverLocked()
}

func (t *resourceTuner) recoverLocked() {
	if t.disk.recover() == 0 || t.retrying || t.stopped {
		return
	}
	t.retrying = true
	go func() {
		for left := ballastRetries; left > 0; left-- {
			select {
			case <-t.closing:
				return
			case <-time.After(ballastRetryInterval):
			}
			t.opMu.Lock()
			if t.stopped || t.disk.recover() == 0 {
				left = 1
			}
			if left == 1 {
				t.retrying = false
			}
			t.opMu.Unlock()
		}
	}()
}

func (t *resourceTuner) status() proto.ResourceTuneStatus {
	t.mu.Lock()
	st := proto.ResourceTuneStatus{ResourceTunePayload: t.setting}
	deadline := t.deadline
	t.mu.Unlock()
	st.Active = st.CPU.Enabled || st.Memory.Enabled || st.Disk.Enabled
	if !deadline.IsZero() {
		if left := time.Until(deadline); left > 0 {
			st.RemainingSec = int64((left + time.Second - 1) / time.Second)
		}
	}

	st.NumCPU = runtime.NumCPU()
	reading, target, ok := t.cpu.latest()
	if !ok {
		reading, ok = t.meter.read()
	}
	st.CPUPercent = -1
	if ok {
		st.CPUPercent, st.SelfCPUPercent = reading.machine, reading.self
	}
	st.CurrentCPUTarget = target

	st.MemTotal, st.MemUsed = sysinfo.MemUsage()
	st.SelfMemBytes, st.CurrentMemTarget = t.mem.latest()

	st.Mounts = resourceMounts()
	st.SelfDiskBytes, st.DiskBusy, st.DiskError = t.disk.latest()
	return st
}

func resourceMounts() []proto.ResourceTuneMount {
	mounts := []proto.ResourceTuneMount{}
	for _, m := range sysinfo.LocalMounts() {
		mounts = append(mounts, proto.ResourceTuneMount{Path: resourceMountPath(m.Path), Total: m.Total, Used: m.Used, Available: m.Available})
	}
	sort.Slice(mounts, func(i, j int) bool { return mounts[i].Path < mounts[j].Path })
	return mounts
}

func handleResourceTuneGet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	if c.resourceTune == nil {
		return nil, fmt.Errorf("当前 Agent 不支持调整资源占用")
	}
	return json.Marshal(c.resourceTune.status())
}

func handleResourceTuneSet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	if c.resourceTune == nil {
		return nil, fmt.Errorf("当前 Agent 不支持调整资源占用")
	}
	var p proto.ResourceTunePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, fmt.Errorf("资源占用参数无效: %w", err)
	}
	if err := c.resourceTune.apply(p); err != nil {
		return nil, err
	}
	return json.Marshal(c.resourceTune.status())
}

// tuneWander moves a target between its bounds, so that a day of it does not
// look like a ruled line: pick a point, drift there over the gap, pick again.
type tuneWander struct {
	min, max       float64
	minGap, maxGap time.Duration
	hop            float64 // largest move per gap; 0 for the whole range
	rng            *rand.Rand

	from, to   float64
	start, end time.Time
}

func newTuneRand() *rand.Rand { return rand.New(rand.NewSource(time.Now().UnixNano())) }

func (w *tuneWander) setRange(min, max float64, now time.Time) {
	if w.min == min && w.max == max && !w.end.IsZero() {
		return
	}
	current := min + w.rng.Float64()*(max-min)
	if !w.end.IsZero() {
		current = clampFloat(w.at(now), min, max) // carry on from where it is
	}
	w.min, w.max = min, max
	w.from, w.to = current, current
	w.plan(now)
}

func (w *tuneWander) plan(now time.Time) {
	low, high := w.min, w.max
	if w.hop > 0 {
		low, high = clampFloat(w.to-w.hop, low, high), clampFloat(w.to+w.hop, low, high)
	}
	w.from, w.to = w.to, low+w.rng.Float64()*(high-low)
	w.start = now
	w.end = now.Add(w.minGap + time.Duration(w.rng.Int63n(int64(w.maxGap-w.minGap)+1)))
}

func (w *tuneWander) at(now time.Time) float64 {
	if !now.Before(w.end) {
		w.plan(now)
	}
	done := float64(now.Sub(w.start)) / float64(w.end.Sub(w.start))
	return clampFloat(w.from+(w.to-w.from)*clampFloat(done, 0, 1), w.min, w.max)
}

func clampFloat(v, low, high float64) float64 {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
