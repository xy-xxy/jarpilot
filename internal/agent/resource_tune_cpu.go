package agent

import (
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
)

const (
	cpuTuneInterval = time.Second
	cpuTuneSlice    = 20 * time.Millisecond
	// The load grows by at most this much per second, so that a short gap in
	// the machine's own work is not filled at once. It drops without a limit.
	cpuTuneRise = 8
	// A worker wakes up late when the machine is busy; this much more is asked
	// of it to make up for that.
	cpuTuneMaxTrim = 10
)

// cpuReading holds percentages of all processors together.
type cpuReading struct{ machine, self float64 }

// cpuMeter measures between two readings of the system's counters.
type cpuMeter struct {
	mu          sync.Mutex
	at          time.Time
	idle, total time.Duration
	self        time.Duration
	last        cpuReading
	valid       bool
}

// sample returns the usage since the previous call; the first call only takes
// the starting point. Where the system has no counters it blocks while
// another program measures.
func (m *cpuMeter) sample() (cpuReading, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sampleLocked()
}

func (m *cpuMeter) sampleLocked() (cpuReading, bool) {
	idle, total, counters := sysinfo.CPUTimes()
	self, selfOK := selfCPUTime()
	now := time.Now()
	if !selfOK {
		return cpuReading{}, false
	}
	if !counters {
		machine, ok := machineCPUPercent()
		after, _ := selfCPUTime()
		spent := percentOf(after-self, time.Since(now)*time.Duration(runtime.NumCPU()))
		if !ok || machine < spent {
			machine = spent
		}
		m.at, m.last, m.valid = time.Now(), cpuReading{machine: machine, self: spent}, true
		return m.last, true
	}
	first := m.at.IsZero()
	dIdle, dTotal, dSelf := idle-m.idle, total-m.total, self-m.self
	m.at, m.idle, m.total, m.self = now, idle, total, self
	if first || dTotal <= 0 {
		return m.last, m.valid && !first
	}
	// Against the same counters rather than the clock: both shares then add up
	// even if processors were added or the sample came late.
	m.last = cpuReading{machine: 100 - percentOf(dIdle, dTotal), self: percentOf(dSelf, dTotal)}
	m.valid = true
	return m.last, true
}

// read is for a caller without a loop of its own: it reuses a fresh result and
// otherwise measures for half a second.
func (m *cpuMeter) read() (cpuReading, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	age := time.Since(m.at)
	if m.valid && age < 900*time.Millisecond {
		return m.last, true
	}
	if _, _, counters := sysinfo.CPUTimes(); counters && (m.at.IsZero() || age > 30*time.Second) {
		m.at, m.valid = time.Time{}, false
		m.sampleLocked()
		time.Sleep(500 * time.Millisecond)
	}
	return m.sampleLocked()
}

func percentOf(part, whole time.Duration) float64 {
	if whole <= 0 {
		return 0
	}
	return clampFloat(float64(part)/float64(whole)*100, 0, 100)
}

// cpuTopUp returns how much of the machine the Agent should keep busy: what
// everything else leaves below the target, and nothing once that reaches it.
func cpuTopUp(target, machine, self float64) float64 {
	other := math.Max(0, machine-self)
	return clampFloat(target-other, 0, proto.ResourceTuneMaxPercent)
}

// cpuLoad is the control loop's state between two steps.
type cpuLoad struct{ desired, trim float64 }

// next turns a measurement into the share of time the workers stay busy.
func (l *cpuLoad) next(target float64, r cpuReading) (percent float64) {
	desired := cpuTopUp(target, r.machine, r.self)
	if desired <= 0 {
		*l = cpuLoad{}
		return 0
	}
	if l.desired > 0 {
		// r.self covers the Agent's other work as well, which counts towards
		// its share: the trim then takes it off the workers.
		l.trim = clampFloat(l.trim+.25*(l.desired-r.self), -proto.ResourceTuneMaxPercent, cpuTuneMaxTrim)
	}
	if desired > l.desired+cpuTuneRise {
		desired = l.desired + cpuTuneRise
	}
	l.desired = desired
	return clampFloat(desired+l.trim, 0, 95)
}

type cpuTuner struct {
	sample  func() (cpuReading, bool)
	workers atomic.Int64

	mu      sync.Mutex
	wander  tuneWander
	stop    chan struct{}
	done    chan struct{}
	reading cpuReading
	target  float64
	at      time.Time
}

func newCPUTuner() *cpuTuner {
	t := &cpuTuner{wander: tuneWander{minGap: 15 * time.Second, maxGap: 40 * time.Second, rng: newTuneRand()}}
	meter := &cpuMeter{}
	t.sample = meter.sample
	return t
}

// set is called by one goroutine at a time.
func (t *cpuTuner) set(r proto.ResourceTuneRange) {
	t.mu.Lock()
	stop, done := t.stop, t.done
	if r.Enabled {
		t.wander.setRange(r.MinPercent, r.MaxPercent, time.Now())
		if stop == nil {
			t.stop, t.done = make(chan struct{}), make(chan struct{})
			go t.run(t.stop, t.done)
		}
		t.mu.Unlock()
		return
	}
	t.stop, t.done = nil, nil
	t.reading, t.target, t.at = cpuReading{}, 0, time.Time{}
	t.wander.end = time.Time{}
	t.mu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

func (t *cpuTuner) workerCount() int {
	return int(t.workers.Load())
}

func (t *cpuTuner) run(stop, done chan struct{}) {
	defer close(done)
	workers := startCPUWorkersCounted(runtime.NumCPU(), &t.workers)
	defer workers.stop()
	ticker := time.NewTicker(cpuTuneInterval)
	defer ticker.Stop()
	var load cpuLoad
	t.sample()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		reading, ok := t.sample()
		t.mu.Lock()
		if t.stop != stop {
			t.mu.Unlock()
			return
		}
		target := t.wander.at(time.Now())
		if ok {
			t.reading, t.at = reading, time.Now()
		}
		t.target = target
		t.mu.Unlock()
		if !ok {
			// Without knowing what the machine does, do nothing.
			load = cpuLoad{}
			workers.setPercent(0)
			continue
		}
		workers.setPercent(load.next(target, reading))
	}
}

// latest returns the controller's last measurement and target; ok is false
// while it has no recent one.
func (t *cpuTuner) latest() (cpuReading, float64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.reading, t.target, t.stop != nil && !t.at.IsZero() && time.Since(t.at) < 5*time.Second
}

// cpuWorkers keep every processor busy for the same share of each slice. They
// start at different points of it, so that the machine's usage stays even.
type cpuWorkers struct {
	share   atomic.Uint64 // float64 bits, 0–1
	stopped atomic.Bool
	active  *atomic.Int64
	wg      sync.WaitGroup
}

func startCPUWorkers(n int) *cpuWorkers {
	return startCPUWorkersCounted(n, nil)
}

func startCPUWorkersCounted(n int, active *atomic.Int64) *cpuWorkers {
	w := &cpuWorkers{active: active}
	start := time.Now()
	for i := 0; i < n; i++ {
		w.wg.Add(1)
		go w.run(start.Add(cpuTuneSlice * time.Duration(i) / time.Duration(n)))
	}
	return w
}

func (w *cpuWorkers) setPercent(percent float64) {
	w.share.Store(math.Float64bits(clampFloat(percent/100, 0, 1)))
}

func (w *cpuWorkers) stop() {
	w.stopped.Store(true)
	w.wg.Wait()
}

// cpuBurnSink keeps the compiler from dropping the arithmetic.
var cpuBurnSink atomic.Uint64

func (w *cpuWorkers) run(phase time.Time) {
	defer w.wg.Done()
	if w.active != nil {
		w.active.Add(1)
		defer w.active.Add(-1)
	}
	// The first start of this worker's slice that is not in the past.
	upcoming := func(now time.Time) time.Time {
		if now.Before(phase) {
			return phase
		}
		return phase.Add((now.Sub(phase)/cpuTuneSlice + 1) * cpuTuneSlice)
	}
	next := phase
	x := uint64(phase.UnixNano()) | 1
	defer func() { cpuBurnSink.Store(x) }()
	for !w.stopped.Load() {
		share := math.Float64frombits(w.share.Load())
		if share <= 0 {
			time.Sleep(2 * cpuTuneSlice)
			next = upcoming(time.Now())
			continue
		}
		now := time.Now()
		if now.Before(next) {
			time.Sleep(next.Sub(now))
			now = time.Now()
		}
		until := now.Add(time.Duration(share * float64(cpuTuneSlice)))
		for round := 1; now.Before(until); round++ {
			for i := 0; i < 20000; i++ {
				x ^= x << 13
				x ^= x >> 7
				x ^= x << 17
			}
			if round%64 == 0 {
				runtime.Gosched() // let the Agent's own work through
			}
			now = time.Now()
		}
		// Behind by more than a slice: the processors are wanted elsewhere.
		if next = next.Add(cpuTuneSlice); now.Sub(next) > cpuTuneSlice {
			next = upcoming(now)
		}
	}
}
