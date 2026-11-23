package agent

import (
	"sync"
	"time"
)

// transferTuner expands after successful batches and backs off when throughput
// drops or requests time out. It measures payload throughput, not link speed.
type transferTuner struct {
	mu               sync.Mutex
	current, maximum int
	epoch            uint64
	successes        int
	windowBytes      int64
	windowStart      time.Time
	previousRate     float64
}

func newTransferTuner(chunks int64) *transferTuner {
	maximum := 64
	if chunks < int64(maximum) {
		maximum = int(chunks)
	}
	if maximum < 1 {
		maximum = 1
	}
	current := 5
	if current > maximum {
		current = maximum
	}
	return &transferTuner{current: current, maximum: maximum, windowStart: time.Now()}
}

func (t *transferTuner) snapshot() (int, uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.current, t.epoch
}

func (t *transferTuner) retry() {
	t.mu.Lock()
	defer t.mu.Unlock()
	next := (t.current + 1) / 2
	if next < 1 {
		next = 1
	}
	if next != t.current {
		t.current = next
		t.epoch++
	}
	t.successes = 0
	t.windowBytes = 0
	t.windowStart = time.Now()
}

func (t *transferTuner) success(size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.successes++
	t.windowBytes += size
	if t.successes < t.current {
		return
	}
	elapsed := time.Since(t.windowStart).Seconds()
	if elapsed <= 0 {
		elapsed = 0.001
	}
	rate := float64(t.windowBytes) / elapsed
	next := t.current
	if t.previousRate > 0 && rate < t.previousRate*0.85 && next > 1 {
		next = (next + 1) / 2
	} else if next < t.maximum {
		next *= 2
		if next > t.maximum {
			next = t.maximum
		}
	}
	if next != t.current {
		t.current = next
		t.epoch++
	}
	t.previousRate = rate
	t.successes = 0
	t.windowBytes = 0
	t.windowStart = time.Now()
}
