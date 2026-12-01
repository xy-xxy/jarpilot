package agent

import (
	"testing"
	"time"

	"jarpilot/internal/proto"
)

type transferRun struct {
	utilization       float64       // share of the link the file used
	meanWait, maxWait time.Duration // how long a page command waits behind file data
	peak              int           // most chunk requests in flight
}

// simulateTransfer moves chunks over a link of the given bandwidth (bytes
// per second) and round trip, with the tuner deciding how many requests are
// in flight, on a virtual clock. Replies queue on the link in order. A page
// command sent with any request waits for the file data queued before it.
func simulateTransfer(bandwidth float64, rtt time.Duration, chunks int) transferRun {
	start := time.Unix(0, 0)
	clock := start
	tuner := newTransferTuner(int64(chunks))
	tuner.now = func() time.Time { return clock }
	tuner.windowStart = clock
	wire := float64(proto.FileChunkSize) * 4 / 3 // base64 inside the JSON reply
	tx := time.Duration(wire / bandwidth * float64(time.Second))
	type flight struct{ sent, arrive time.Time }
	var inflight []flight
	linkFree := clock
	sent, done := 0, 0
	var run transferRun
	var waits time.Duration
	for done < chunks {
		desired, _ := tuner.snapshot()
		for len(inflight) < desired && sent < chunks {
			at := clock.Add(rtt / 2)
			begin := at
			if linkFree.After(begin) {
				begin = linkFree
			}
			wait := begin.Sub(at)
			waits += wait
			if wait > run.maxWait {
				run.maxWait = wait
			}
			linkFree = begin.Add(tx)
			inflight = append(inflight, flight{clock, linkFree.Add(rtt / 2)})
			sent++
		}
		if len(inflight) > run.peak {
			run.peak = len(inflight)
		}
		next := inflight[0]
		inflight = inflight[1:]
		clock = next.arrive
		tuner.success(proto.FileChunkSize, next.arrive.Sub(next.sent))
		done++
	}
	ideal := float64(chunks) * wire / bandwidth
	run.utilization = ideal / clock.Sub(start).Seconds()
	run.meanWait = waits / time.Duration(sent)
	return run
}

// On a slow line, a long one and a LAN, the file still uses most of the link
// while a command from the page waits behind little file data: about one
// chunk on the wire, or the queue target where chunks are quick. The former
// tuner kept doubling while throughput held, up to 64 chunks (21 MB) in
// flight, and commands waited that long behind them.
func TestTransferKeepsTheLinkBusyAndTheQueueShort(t *testing.T) {
	for _, tc := range []struct {
		name      string
		bandwidth float64
		rtt       time.Duration
		chunks    int
	}{
		{"10 Mbps line", 1.25e6, 20 * time.Millisecond, 200},
		{"2 Mbps line", 0.25e6, 40 * time.Millisecond, 60},
		{"100 Mbps, 200 ms away", 12.5e6, 200 * time.Millisecond, 600},
		{"gigabit LAN", 125e6, time.Millisecond, 800},
	} {
		run := simulateTransfer(tc.bandwidth, tc.rtt, tc.chunks)
		tx := time.Duration(float64(proto.FileChunkSize) * 4 / 3 / tc.bandwidth * float64(time.Second))
		bound := 2*transferQueueTarget + tx
		t.Logf("%s: link %.0f%%, page command waits %v on average, %v at most, %d in flight at most (one chunk on the wire: %v)",
			tc.name, run.utilization*100, run.meanWait.Round(time.Millisecond), run.maxWait.Round(time.Millisecond), run.peak, tx.Round(time.Millisecond))
		if run.utilization < 0.85 {
			t.Errorf("%s: the file used only %.0f%% of the link", tc.name, run.utilization*100)
		}
		if run.meanWait > bound {
			t.Errorf("%s: page commands waited %v on average, want at most %v", tc.name, run.meanWait, bound)
		}
	}
}

// Chunks that come back later and later (a queue building up) make the
// transfer send fewer at once; quick ones let it grow, doubling only until
// the first queue and by one after; replies to requests sent before a back-off
// do not count; a timed-out request halves it.
func TestTransferTunerFollowsTheQueue(t *testing.T) {
	clock := time.Unix(0, 0)
	tuner := newTransferTuner(100)
	tuner.now = func() time.Time { return clock }
	tuner.windowStart = clock
	feed := func(n int, latency time.Duration) int {
		for i := 0; i < n; i++ {
			clock = clock.Add(latency / 4)
			tuner.success(proto.FileChunkSize, latency)
		}
		got, _ := tuner.snapshot()
		return got
	}
	window := func(latency time.Duration) int {
		current, _ := tuner.snapshot()
		return feed(current, latency)
	}
	if current, _ := tuner.snapshot(); current != 2 {
		t.Fatalf("starts with %d in flight", current)
	}
	// Quick replies and rising throughput: double.
	if got := window(20 * time.Millisecond); got != 4 {
		t.Fatalf("did not grow: %d", got)
	}
	// Replies queue 150 ms behind the quickest: send a quarter fewer.
	if got := window(170 * time.Millisecond); got != 3 {
		t.Fatalf("did not back off a little: %d", got)
	}
	// The four sent before the back-off still show the queue: ignored.
	if got := feed(4, time.Second); got != 3 {
		t.Fatalf("replies sent before the back-off counted: %d", got)
	}
	// Far behind: halve.
	if got := window(time.Second); got != 1 {
		t.Fatalf("did not halve: %d", got)
	}
	feed(3, time.Second)
	// Quick again after a queue: one more, not double.
	if got := window(20 * time.Millisecond); got != 2 {
		t.Fatalf("after a queue grew to %d, want 2", got)
	}
	if got := window(20 * time.Millisecond); got != 3 {
		t.Fatalf("after a queue grew to %d, want 3", got)
	}
	tuner.retry()
	if got, _ := tuner.snapshot(); got != 2 {
		t.Fatalf("retry did not halve: %d", got)
	}
	if got, _ := newTransferTuner(1).snapshot(); got != 1 {
		t.Fatalf("one-chunk file starts with %d", got)
	}
	if maximum := newTransferTuner(1000).maximum; maximum != 64 {
		t.Fatalf("maximum %d", maximum)
	}
}
