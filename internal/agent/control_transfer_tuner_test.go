package agent

import (
	"testing"
	"time"
)

func TestTransferTunerAdjustsConcurrency(t *testing.T) {
	tuner := newTransferTuner(100)
	if current, _ := tuner.snapshot(); current != 5 {
		t.Fatalf("initial workers=%d", current)
	}
	tuner.retry()
	if current, epoch := tuner.snapshot(); current != 3 || epoch == 0 {
		t.Fatalf("retry did not reduce workers: %d epoch=%d", current, epoch)
	}
	for i := 0; i < 6; i++ {
		tuner.success(256 << 10)
	}
	if current, _ := tuner.snapshot(); current != 6 {
		t.Fatalf("sustained success did not increase workers: %d", current)
	}
	tuner.mu.Lock()
	tuner.previousRate = 1e12
	tuner.windowStart = time.Now().Add(-time.Minute)
	tuner.successes = 0
	tuner.mu.Unlock()
	for i := 0; i < 6; i++ {
		tuner.success(1)
	}
	if current, _ := tuner.snapshot(); current != 3 {
		t.Fatalf("throughput regression did not reduce workers: %d", current)
	}
	limited := newTransferTuner(2)
	if current, _ := limited.snapshot(); current != 2 {
		t.Fatalf("small transfer started excess workers: %d", current)
	}
	if maximum := newTransferTuner(100).maximum; maximum != 64 {
		t.Fatalf("large transfer maximum workers=%d, want 64", maximum)
	}
	growing := newTransferTuner(200)
	for _, want := range []int{10, 20, 40, 64} {
		current, _ := growing.snapshot()
		growing.mu.Lock()
		growing.previousRate = 0
		growing.mu.Unlock()
		for i := 0; i < current; i++ {
			growing.success(256 << 10)
		}
		if got, _ := growing.snapshot(); got != want {
			t.Fatalf("workers grew to %d, want %d", got, want)
		}
	}
}
