package agent

import (
	"os"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
)

const (
	memTuneInterval  = 2 * time.Second
	memTuneBlock     = 8 << 20
	memTunePage      = 4096
	memTuneGrowStep  = 256 << 20
	memTuneGrowPause = 200 * time.Millisecond
	memTuneReserve   = 512 << 20
	// A 32-bit process has at most 2 GiB of addresses, which the Agent's own
	// heap and the files it maps must fit into as well.
	memTuneMax32 = 768 << 20
	// Less than this missing from the resident set is rounding or the Agent's
	// bookkeeping, not memory the system has taken back.
	memTuneEvicted = 64 << 20

	is32Bit = ^uintptr(0) == 0xffffffff
)

// memReading is what one step of the controller decides from.
type memReading struct {
	total, used uint64 // physical memory of the machine
	held        uint64 // held by the controller
	resident    uint64 // the part of it in physical memory
	headroom    uint64 // see sysinfo.MemHeadroom
	limited     bool
}

func memTuneReserveFor(total uint64) uint64 {
	if reserve := total / 10; reserve > memTuneReserve {
		return reserve
	}
	return memTuneReserve
}

// memTopUp returns how much the controller should hold, and whether what
// everything else uses leaves no room for the reserve: then it must give back
// to the last block.
func memTopUp(percent float64, r memReading) (want uint64, tight bool) {
	reserve := memTuneReserveFor(r.total)
	if r.total <= reserve {
		return 0, true
	}
	limit := uint64(float64(r.total) * percent / 100)
	if most := r.total - reserve; limit > most {
		limit = most
	}
	tight = r.used > r.total-reserve
	other := uint64(0)
	if r.used > r.resident {
		other = r.used - r.resident
	}
	if other >= limit {
		return 0, true
	}
	want = limit - other
	if r.limited {
		most := r.held + r.headroom
		if most <= reserve {
			return 0, true
		}
		if most -= reserve; want > most {
			want, tight = most, true
		}
	}
	if is32Bit && want > memTuneMax32 {
		want = memTuneMax32
	}
	return want, tight
}

type memTuner struct {
	read  func(held uint64) memReading
	alloc func(size int) ([]byte, error)
	free  func([]byte) error

	mu     sync.Mutex
	wander tuneWander
	stop   chan struct{}
	done   chan struct{}
	held   uint64
	target float64

	// blocks belongs to the running controller; the oldest come first.
	blocks [][]byte
}

func newMemTuner() *memTuner {
	return &memTuner{
		read: readMachineMemory, alloc: allocResourceMemory, free: freeResourceMemory,
		// Every move means giving back or touching memory: keep them small.
		wander: tuneWander{minGap: 30 * time.Second, maxGap: 60 * time.Second, hop: 3, rng: newTuneRand()},
	}
}

func readMachineMemory(held uint64) memReading {
	r := memReading{held: held, resident: held}
	r.total, r.used = sysinfo.MemUsage()
	if held > 0 {
		if rss := procRSS(os.Getpid()); rss > 0 && rss < held {
			r.resident = rss
		}
	}
	r.headroom, r.limited = sysinfo.MemHeadroom()
	return r
}

// set is called by one goroutine at a time.
func (t *memTuner) set(r proto.ResourceTuneRange) {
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
	t.target = 0
	t.wander.end = time.Time{}
	t.mu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

func (t *memTuner) run(stop, done chan struct{}) {
	defer close(done)
	defer t.release(^uint64(0))
	ticker := time.NewTicker(memTuneInterval)
	defer ticker.Stop()
	for {
		for t.step(time.Now(), stop) {
			select {
			case <-stop:
				return
			case <-time.After(memTuneGrowPause):
			}
		}
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

// step measures once and then gives back or takes a bounded amount. It reports
// whether more is still to be taken.
func (t *memTuner) step(now time.Time, stop <-chan struct{}) (more bool) {
	t.mu.Lock()
	percent := t.wander.at(now)
	t.target = percent
	held := t.held
	t.mu.Unlock()
	r := t.read(held)
	if r.total == 0 { // unknown: hold nothing
		t.release(held)
		return false
	}
	want, tight := memTopUp(percent, r)
	want -= want % memTuneBlock
	// Other memory moves by a few megabytes all the time; do not follow that.
	slack := r.total / 400
	if slack < memTuneBlock {
		slack = memTuneBlock
	}
	switch evicted := held - r.resident; {
	case held > want && (tight || held-want > slack):
		t.release(held - want)
		return false
	case evicted > memTuneEvicted:
		// The system has swapped out or trimmed part of it because it needs
		// the room. Holding that part is pointless, and taking more instead
		// would only fill the swap space.
		t.release(evicted)
		return false
	case held > want || want-held < slack && held > 0:
		return false
	}
	missing := want - held
	if missing > memTuneGrowStep {
		missing, more = memTuneGrowStep, true
	}
	for ; missing >= memTuneBlock; missing -= memTuneBlock {
		select {
		case <-stop:
			return false
		default:
		}
		block, err := t.alloc(memTuneBlock)
		if err != nil {
			return false // the system will not give more; look again next time
		}
		touchResourceMemory(block)
		t.blocks = append(t.blocks, block)
		t.addHeld(memTuneBlock)
	}
	return more
}

// touchResourceMemory writes to every page, as untouched pages take no
// physical memory. The contents differ so that they are not merged either.
func touchResourceMemory(block []byte) {
	for i, page := 0, 0; i < len(block); i, page = i+memTunePage, page+1 {
		value := byte(page*131 + 0x5A)
		if value == 0 {
			value = 1
		}
		block[i] = value
	}
}

// release gives at least size bytes back to the system at once, oldest first:
// those are the ones most likely to have been swapped out.
func (t *memTuner) release(size uint64) {
	count := 0
	for released := uint64(0); count < len(t.blocks) && released < size; count++ {
		if err := t.free(t.blocks[count]); err != nil {
			break
		}
		t.blocks[count] = nil
		released += memTuneBlock
		t.addHeld(-memTuneBlock)
	}
	t.blocks = append([][]byte(nil), t.blocks[count:]...)
}

func (t *memTuner) addHeld(delta int64) {
	t.mu.Lock()
	t.held = uint64(int64(t.held) + delta)
	t.mu.Unlock()
}

func (t *memTuner) latest() (held uint64, target float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.held, t.target
}
