package agent

import (
	"sync"
	"time"
)

// transferQueueTarget is how much longer than the quickest chunk a chunk may
// take, on average, before the transfer backs off. Past the point where the
// link is full, more chunks in flight add nothing but waiting in queues, and
// everything else sent over the same link waits in the same queues: the
// commands the page sends to this machine, and to others behind the same
// link. Keeping the queue this short leaves the page usable during uploads.
const transferQueueTarget = 100 * time.Millisecond

// transferTuner sets how many chunk requests are in flight. At first it
// doubles while chunks come back about as quickly as the quickest one did and
// throughput still rises. Once chunks have queued, it adds one while they come
// back quickly, holds while they queue a little, and backs off when they queue
// longer than the target or a request times out. After backing off it ignores
// the chunks already in flight: they were sent before, and still show the
// queue being drained.
type transferTuner struct {
	mu               sync.Mutex
	current, maximum int
	epoch            uint64
	successes        int
	windowBytes      int64
	windowStart      time.Time
	windowLatency    time.Duration
	minLatency       time.Duration
	previousRate     float64
	slowStart        bool
	settle           int
	now              func() time.Time
}

func newTransferTuner(chunks int64) *transferTuner {
	maximum := 64
	if chunks < int64(maximum) {
		maximum = int(chunks)
	}
	if maximum < 1 {
		maximum = 1
	}
	current := 2
	if current > maximum {
		current = maximum
	}
	return &transferTuner{current: current, maximum: maximum, windowStart: time.Now(), slowStart: true, now: time.Now}
}

func (t *transferTuner) snapshot() (int, uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.current, t.epoch
}

func (t *transferTuner) set(next int) {
	if next < 1 {
		next = 1
	}
	if next > t.maximum {
		next = t.maximum
	}
	if next < t.current {
		t.slowStart = false
		t.settle = t.current
	}
	if next != t.current {
		t.current = next
		t.epoch++
	}
}

func (t *transferTuner) resetWindow() {
	t.successes = 0
	t.windowBytes = 0
	t.windowLatency = 0
	t.windowStart = t.now()
}

// resume starts a new window after a paused distribution continues: the time
// spent paused says nothing about the link.
func (t *transferTuner) resume() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resetWindow()
}

func (t *transferTuner) retry() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.set((t.current + 1) / 2)
	t.resetWindow()
}

// success records one chunk of size bytes that took latency from request to
// arrival. Every current chunks it decides the next number in flight.
func (t *transferTuner) success(size int64, latency time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if latency > 0 && (t.minLatency == 0 || latency < t.minLatency) {
		t.minLatency = latency
	}
	if t.settle > 0 {
		t.settle--
		if t.settle == 0 {
			t.resetWindow()
		}
		return
	}
	t.successes++
	t.windowBytes += size
	t.windowLatency += latency
	if t.successes < t.current {
		return
	}
	// A window cannot really be shorter than one chunk takes; one that looks
	// shorter (replies that queued up arriving together) would overstate the
	// rate and make every later window look slower.
	elapsed := t.now().Sub(t.windowStart)
	if elapsed < t.minLatency {
		elapsed = t.minLatency
	}
	if elapsed <= 0 {
		elapsed = time.Millisecond
	}
	rate := float64(t.windowBytes) / elapsed.Seconds()
	queued := t.windowLatency/time.Duration(t.successes) - t.minLatency
	switch {
	case queued > 4*transferQueueTarget:
		t.set(t.current / 2)
	case queued > transferQueueTarget:
		t.set(t.current - (t.current+3)/4)
	case queued > transferQueueTarget/2:
	case !t.slowStart:
		t.set(t.current + 1)
	case t.previousRate == 0 || rate >= t.previousRate*1.05:
		t.set(t.current * 2)
	}
	t.previousRate = rate
	t.resetWindow()
}
