package agent

import (
	"encoding/json"
	"errors"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
)

const mib = 1 << 20

func tuneRange(min, max float64) proto.ResourceTuneRange {
	return proto.ResourceTuneRange{Enabled: true, MinPercent: min, MaxPercent: max}
}

func TestResourceTuneValidation(t *testing.T) {
	disk := func(path string, percent float64) proto.ResourceTuneDisk {
		return proto.ResourceTuneDisk{Enabled: true, Path: path, TargetPercent: percent}
	}
	for name, p := range map[string]proto.ResourceTunePayload{
		"cpu over the limit":       {CPU: tuneRange(30, 85.1)},
		"cpu min above max":        {CPU: tuneRange(50, 40)},
		"cpu min below one":        {CPU: tuneRange(0.5, 40)},
		"cpu not a number":         {CPU: tuneRange(math.NaN(), 40)},
		"cpu negative, off":        {CPU: proto.ResourceTuneRange{MinPercent: -1}},
		"memory over the limit":    {Memory: tuneRange(30, 100)},
		"memory min above max":     {Memory: tuneRange(50, 49)},
		"disk over the limit":      {Disk: disk("/data", 86)},
		"disk zero":                {Disk: disk("/data", 0)},
		"disk without a path":      {Disk: disk("  ", 50)},
		"duration negative":        {CPU: tuneRange(30, 40), DurationMinutes: -1},
		"duration above 30 days":   {CPU: tuneRange(30, 40), DurationMinutes: 43201},
		"off but outside the rest": {Disk: proto.ResourceTuneDisk{TargetPercent: 90}},
	} {
		if _, err := proto.NormalizeResourceTune(p); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	got, err := proto.NormalizeResourceTune(proto.ResourceTunePayload{CPU: tuneRange(1, 85), Memory: proto.ResourceTuneRange{MinPercent: 20, MaxPercent: 10}, DurationMinutes: 43200})
	if err != nil || got.CPU != tuneRange(1, 85) || got.Memory != (proto.ResourceTuneRange{}) || got.DurationMinutes != 43200 {
		t.Fatalf("normalized = %+v, %v", got, err)
	}
	if got, err = proto.NormalizeResourceTune(proto.ResourceTunePayload{DurationMinutes: 30}); err != nil || got != (proto.ResourceTunePayload{}) {
		t.Fatalf("everything off = %+v, %v", got, err)
	}
}

func TestResourceTuneCPUTopUpYields(t *testing.T) {
	for _, tc := range []struct{ target, machine, self, want float64 }{
		{40, 10, 0, 30},   // fills the gap
		{40, 40, 30, 30},  // holds it
		{40, 60, 30, 10},  // the machine's own work grew
		{40, 70, 30, 0},   // it reached the target
		{40, 100, 10, 0},  // and went past it
		{40, 5, 8, 40},    // rounding: never below zero work of others
		{100, 0, 0, 85},   // never more than the limit
		{30, 30.1, 0, 0},  // just above
		{30, 29.5, 0, .5}, // just below
	} {
		if got := cpuTopUp(tc.target, tc.machine, tc.self); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("cpuTopUp(%v, %v, %v) = %v, want %v", tc.target, tc.machine, tc.self, got, tc.want)
		}
	}

	// A machine whose other work is constant settles on the target, and gives
	// everything back in the step after that work passes it.
	var load cpuLoad
	other, self := 12.0, 0.0
	for i := 0; i < 30; i++ {
		self = load.next(45, cpuReading{machine: other + self, self: self}) * .9 // workers fall short by a tenth
	}
	if total := other + self; math.Abs(total-45) > 1 {
		t.Fatalf("settled at %.1f%%, want 45%%", total)
	}
	if got := load.next(45, cpuReading{machine: 50 + self, self: self}); got != 0 || load != (cpuLoad{}) {
		t.Fatalf("still asks for %.1f%% with the machine above the target", got)
	}
	// Coming back is gradual.
	if got := load.next(45, cpuReading{machine: 5}); got <= 0 || got > cpuTuneRise {
		t.Fatalf("first step after a pause = %.1f%%", got)
	}
}

func TestResourceTuneWanderStaysInside(t *testing.T) {
	w := tuneWander{minGap: 15 * time.Second, maxGap: 40 * time.Second, rng: rand.New(rand.NewSource(1))}
	now := time.Unix(1_700_000_000, 0)
	w.setRange(30, 45, now)
	low, high, last := 100.0, 0.0, w.at(now)
	for i := 0; i < 3600; i++ {
		now = now.Add(time.Second)
		v := w.at(now)
		if v < 30 || v > 45 {
			t.Fatalf("target %.2f left the range", v)
		}
		if math.Abs(v-last) > 1.01 { // 15 points in at least 15 seconds
			t.Fatalf("target jumped from %.2f to %.2f", last, v)
		}
		low, high, last = math.Min(low, v), math.Max(high, v), v
	}
	if high-low < 8 {
		t.Fatalf("target only moved between %.1f and %.1f", low, high)
	}
	w.setRange(60, 60, now)
	for i := 0; i < 100; i++ {
		if v := w.at(now.Add(time.Duration(i) * time.Second)); v != 60 {
			t.Fatalf("fixed target = %v", v)
		}
	}
	w.hop = 3
	w.setRange(10, 80, now)
	for i := 0; i < 50; i++ {
		before := w.to
		w.plan(now)
		if math.Abs(w.to-before) > 3 {
			t.Fatalf("hopped from %v to %v", before, w.to)
		}
	}
}

func TestResourceTuneCPUWorkers(t *testing.T) {
	spent := func(percent float64) float64 {
		w := startCPUWorkers(runtime.NumCPU())
		w.setPercent(percent)
		time.Sleep(3 * cpuTuneSlice)
		began, start := time.Now(), mustSelfCPU(t)
		time.Sleep(400 * time.Millisecond)
		used, wall := mustSelfCPU(t)-start, time.Since(began)
		w.stop()
		return percentOf(used, wall*time.Duration(runtime.NumCPU()))
	}
	if idle := spent(0); idle > 8 {
		t.Errorf("idle workers used %.1f%%", idle)
	}
	// The test machine may be busy itself: only the upper bound is exact.
	if busy := spent(40); busy < 4 || busy > 60 {
		t.Errorf("workers at 40%% used %.1f%%", busy)
	}

	tuner := newCPUTuner()
	var machine atomic.Int64
	tuner.sample = func() (cpuReading, bool) { return cpuReading{machine: float64(machine.Load())}, true }
	tuner.set(tuneRange(20, 20))
	waitTune(t, "a first measurement", func() bool {
		_, target, ok := tuner.latest()
		return ok && target == 20 && tuner.workerCount() == runtime.NumCPU()
	})
	if got := tuner.workerCount(); got != runtime.NumCPU() {
		t.Fatalf("active workers = %d, want %d", got, runtime.NumCPU())
	}
	tuner.set(proto.ResourceTuneRange{})
	if _, target, ok := tuner.latest(); ok || target != 0 {
		t.Fatalf("still reports a target of %v after being turned off", target)
	}
	if got := tuner.workerCount(); got != 0 {
		t.Fatalf("workers still running: %d active, want 0", got)
	}
}

func mustSelfCPU(t *testing.T) time.Duration {
	t.Helper()
	used, ok := selfCPUTime()
	if !ok {
		t.Fatal("cannot read the process's CPU time")
	}
	return used
}

func waitTune(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ready(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestResourceTuneMemoryTopUp(t *testing.T) {
	const gib = 1 << 30
	for name, tc := range map[string]struct {
		percent float64
		r       memReading
		want    uint64
		tight   bool
	}{
		"fills the gap":            {50, memReading{total: 100 * gib, used: 20 * gib}, 30 * gib, false},
		"holds it":                 {50, memReading{total: 100 * gib, used: 50 * gib, held: 30 * gib, resident: 30 * gib}, 30 * gib, false},
		"gives way":                {50, memReading{total: 100 * gib, used: 60 * gib, held: 30 * gib, resident: 30 * gib}, 20 * gib, false},
		"others reach the target":  {50, memReading{total: 100 * gib, used: 80 * gib, held: 30 * gib, resident: 30 * gib}, 0, true},
		"keeps a tenth free":       {85, memReading{total: 4 * gib, used: gib}, 4*gib*85/100 - gib, false},
		"keeps 512 MiB free":       {85, memReading{total: 2 * gib, used: gib}, gib / 2, false},
		"below the reserve":        {80, memReading{total: 10 * gib, used: 10*gib - gib/2, held: 2 * gib, resident: 2 * gib}, gib / 2, true},
		"tiny machine":             {80, memReading{total: gib / 2, used: 10 * mib}, 0, true},
		"swapped out is not used":  {50, memReading{total: 100 * gib, used: 30 * gib, held: 30 * gib, resident: 10 * gib}, 30 * gib, false},
		"commit or cgroup limit":   {50, memReading{total: 10 * gib, used: gib, held: gib, resident: gib, headroom: 2 * gib, limited: true}, 2 * gib, true},
		"nothing below that limit": {50, memReading{total: 10 * gib, used: gib, headroom: gib / 2, limited: true}, 0, true},
	} {
		if is32Bit && tc.want > memTuneMax32 {
			tc.want = memTuneMax32
		}
		want, tight := memTopUp(tc.percent, tc.r)
		if diff := int64(want) - int64(tc.want); diff > 1 || diff < -1 || tight != tc.tight {
			t.Errorf("%s: %d tight=%v, want %d tight=%v", name, want, tight, tc.want, tc.tight)
		}
	}
}

func TestResourceTuneMemoryIsRealAndReturned(t *testing.T) {
	tuner := newMemTuner()
	var other, evicted atomic.Uint64
	other.Store(300 * mib)
	tuner.read = func(held uint64) memReading {
		return memReading{total: 2048 * mib, used: other.Load() + held - evicted.Load(), held: held, resident: held - evicted.Load()}
	}
	var freed atomic.Int64
	free := tuner.free
	tuner.free = func(b []byte) error { freed.Add(1); return free(b) }
	tuner.wander.setRange(25, 25, time.Now()) // 512 MiB
	stop := make(chan struct{})
	before := procRSS(os.Getpid())
	for tuner.step(time.Now(), stop) {
	}
	held, target := tuner.latest()
	if held != 208*mib || target != 25 {
		t.Fatalf("holds %d MiB at %v%%, want 208 MiB", held/mib, target)
	}
	for _, block := range tuner.blocks {
		for i := 0; i < len(block); i += memTunePage {
			if block[i] == 0 {
				t.Fatal("a page was not written to")
			}
		}
	}
	if rss := procRSS(os.Getpid()); before > 0 && rss < before+150*mib {
		t.Errorf("resident set grew from %d to %d MiB only", before/mib, rss/mib)
	}
	// A little more of other work is not followed, a lot is, at once.
	other.Add(4 * mib)
	tuner.step(time.Now(), stop)
	if held, _ = tuner.latest(); held != 208*mib {
		t.Fatalf("followed a change of 4 MiB: %d MiB", held/mib)
	}
	other.Store(400 * mib)
	tuner.step(time.Now(), stop)
	if held, _ = tuner.latest(); held != 112*mib || freed.Load() != 12 {
		t.Fatalf("holds %d MiB after the others grew, %d blocks returned", held/mib, freed.Load())
	}
	// What the system swapped out is given up, not taken a second time.
	evicted.Store(80 * mib)
	tuner.step(time.Now(), stop)
	if held, _ = tuner.latest(); held != 32*mib {
		t.Fatalf("holds %d MiB after 80 MiB were swapped out", held/mib)
	}
	evicted.Store(0)
	for tuner.step(time.Now(), stop) {
	}
	other.Store(600 * mib)
	tuner.step(time.Now(), stop)
	if held, _ = tuner.latest(); held != 0 || len(tuner.blocks) != 0 {
		t.Fatalf("still holds %d MiB with the others above the target", held/mib)
	}

	// The same through the running controller.
	other.Store(300 * mib)
	tuner.set(tuneRange(25, 25))
	waitTune(t, "the memory to be taken", func() bool { held, _ := tuner.latest(); return held == 208*mib })
	tuner.set(proto.ResourceTuneRange{})
	if held, target = tuner.latest(); held != 0 || target != 0 {
		t.Fatalf("holds %d MiB after being turned off", held/mib)
	}
}

// fakePartition is a partition of the given size holding dir's ballast and
// other files.
type fakePartition struct {
	dir   string
	total uint64
	other atomic.Uint64
}

func newTestDiskTuner(t *testing.T, totalMiB, otherMiB uint64) (*diskTuner, *fakePartition) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &fakePartition{dir: dir, total: totalMiB * mib}
	p.other.Store(otherMiB * mib)
	d := newDiskTuner(filepath.Join(t.TempDir(), "resource_ballast_cleanup.json"))
	p.attach(d)
	return d, p
}

func (p *fakePartition) attach(d *diskTuner) {
	d.usage = func(string) (sysinfo.MountUsage, bool) {
		used := p.other.Load()
		if info, err := os.Stat(ballastFile(filepath.Join(p.dir, ballastDirName))); err == nil {
			used += fileAllocation(info)
		}
		return sysinfo.MountUsage{Path: p.dir, Total: p.total, Used: used, Available: p.total - used}, true
	}
	d.mountOf = func(string) (string, error) { return p.dir, nil }
	d.minDiskReserveBytes = 4 * mib
	d.interval = 20 * time.Millisecond
}

func (p *fakePartition) ballast() string { return ballastFile(filepath.Join(p.dir, ballastDirName)) }

func (p *fakePartition) setting(percent float64) proto.ResourceTuneDisk {
	return proto.ResourceTuneDisk{Enabled: true, Path: p.dir, TargetPercent: percent}
}

// near allows for the filesystem's block size.
func near(got, want uint64) bool { return got+mib/2 > want && got < want+mib/2 }

func TestResourceTuneDiskTopUp(t *testing.T) {
	const gib = 1 << 30
	for name, tc := range map[string]struct {
		percent                float64
		total, used, available uint64
		held, want             uint64
	}{
		"fills the gap":         {60, 100 * gib, 20 * gib, 80 * gib, 0, 40 * gib},
		"gives way":             {60, 100 * gib, 70 * gib, 30 * gib, 40 * gib, 30 * gib},
		"others at the target":  {60, 100 * gib, 100 * gib, 0, 40 * gib, 0},
		"keeps a tenth free":    {85, 1000 * gib, 0, 900 * gib, 0, 765 * gib},
		"keeps 2 GiB free":      {85, 10 * gib, 5 * gib, 5 * gib, 0, 3 * gib},
		"small partition":       {85, gib, 0, gib, 0, 0},
		"over the limit anyway": {99, 1000 * gib, 0, 1000 * gib, 0, 850 * gib},
		"reserved blocks count": {50, 100 * gib, 20 * gib, 75 * gib, 0, 95*gib/2 - 20*gib},
	} {
		if got := diskTopUp(tc.percent, tc.total, tc.used, tc.available, tc.held, diskTuneReserve); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

func TestResourceTuneDiskFollowsTheTarget(t *testing.T) {
	for _, mode := range []string{"platform", "written"} {
		t.Run(mode, func(t *testing.T) {
			d, p := newTestDiskTuner(t, 100, 20)
			if mode == "written" {
				d.preallocate = nil
			}
			keep := filepath.Join(p.dir, "user.txt")
			if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			size := func(want uint64) func() bool {
				return func() bool { held, busy, _ := d.latest(); return !busy && near(held, want*mib) }
			}
			if err := d.set(p.setting(50)); err != nil {
				t.Fatal(err)
			}
			waitTune(t, "30 MiB of ballast", size(30))
			info, err := os.Stat(p.ballast())
			if err != nil || !near(fileAllocation(info), 30*mib) {
				t.Fatalf("file takes %v, %v", info, err)
			}
			data, err := os.ReadFile(p.ballast())
			if err != nil || !strings.HasPrefix(string(data), ballastMagic) {
				t.Fatalf("header missing: %v", err)
			}
			if mode == "written" || runtime.GOOS != "linux" {
				if zero := strings.Count(string(data[len(data)/2:len(data)/2+mib]), "\x00"); zero > mib/64 {
					t.Fatalf("%d of %d bytes are zero", zero, mib)
				}
			}
			entries, err := d.manifest.load()
			if err != nil || len(entries) != 1 || entries[0].Dir != filepath.Join(p.dir, ballastDirName) {
				t.Fatalf("manifest = %+v, %v", entries, err)
			}

			if err := d.set(p.setting(60)); err != nil {
				t.Fatal(err)
			}
			waitTune(t, "40 MiB after raising the target", size(40))
			if err := d.set(p.setting(40)); err != nil {
				t.Fatal(err)
			}
			waitTune(t, "20 MiB after lowering it", size(20))
			p.other.Store(35 * mib) // the machine's own files grow
			waitTune(t, "5 MiB after others took space", size(5))
			p.other.Store(70 * mib)
			waitTune(t, "the file to disappear", func() bool { _, err := os.Stat(p.ballast()); return os.IsNotExist(err) })
			p.other.Store(20 * mib)
			waitTune(t, "20 MiB after they left again", size(20))
			if err := d.set(p.setting(85)); err != nil {
				t.Fatal(err)
			}
			waitTune(t, "65 MiB at the highest target", size(65))

			if err := d.set(proto.ResourceTuneDisk{}); err != nil {
				t.Fatal(err)
			}
			left, _ := os.ReadDir(p.dir)
			if len(left) != 1 || left[0].Name() != "user.txt" {
				t.Fatalf("left behind: %v", left)
			}
			if _, err := os.Stat(d.manifest.path); !os.IsNotExist(err) {
				t.Fatalf("manifest still there: %v", err)
			}
			if held, busy, message := d.latest(); held != 0 || busy || message != "" {
				t.Fatalf("status after turning off: %d %v %q", held, busy, message)
			}
		})
	}
}

func TestResourceTuneDiskReserveWins(t *testing.T) {
	d, p := newTestDiskTuner(t, 100, 20)
	d.minDiskReserveBytes = 60 * mib // 40 MiB may be used at most
	if err := d.set(p.setting(80)); err != nil {
		t.Fatal(err)
	}
	waitTune(t, "20 MiB of ballast", func() bool { held, busy, _ := d.latest(); return !busy && near(held, 20*mib) })
	p.other.Store(41 * mib)
	waitTune(t, "the space to be returned", func() bool { held, _, _ := d.latest(); return held == 0 })
	if err := d.set(proto.ResourceTuneDisk{}); err != nil {
		t.Fatal(err)
	}
}

func TestResourceTuneDiskWriteFailureStopsGrowing(t *testing.T) {
	d, p := newTestDiskTuner(t, 100, 20)
	d.interval = time.Hour
	d.preallocate = func(f *os.File, offset, length int64) error { return errors.New("no space left on device") }
	if err := d.set(p.setting(50)); err != nil {
		t.Fatal(err)
	}
	waitTune(t, "the failure to be reported", func() bool {
		_, busy, message := d.latest()
		return !busy && strings.Contains(message, "no space left")
	})
	if info, err := os.Stat(p.ballast()); err != nil || info.Size() != int64(len(ballastMagic)) {
		t.Fatalf("file after the failure: %v, %v", info, err)
	}
	if err := d.set(proto.ResourceTuneDisk{}); err != nil {
		t.Fatal(err)
	}
}

func TestResourceTuneDiskPaths(t *testing.T) {
	d, p := newTestDiskTuner(t, 100, 20)
	file := filepath.Join(p.dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.dir, "real", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.dir, "real", ballastDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := d.checkPath(filepath.Join(p.dir, "real", ".", "sub") + string(filepath.Separator)); err != nil || got != filepath.Join(p.dir, "real", "sub") {
		t.Fatalf("checkPath = %q, %v", got, err)
	}
	refused := []string{"", "data", "./data", "../data", file, filepath.Join(p.dir, "missing"), filepath.Join(p.dir, "real", ballastDirName)}
	if err := os.Symlink(filepath.Join(p.dir, "real"), filepath.Join(p.dir, "link")); err == nil {
		refused = append(refused, filepath.Join(p.dir, "link"), filepath.Join(p.dir, "link", "sub"))
	}
	for _, path := range refused {
		if got, err := d.checkPath(path); err == nil {
			t.Errorf("checkPath(%q) = %q", path, got)
		}
	}
	// A path that is on no local partition (tmpfs, network) is refused.
	if _, err := resourceDiskMount(p.dir, nil); err == nil {
		t.Error("accepted a directory without a partition")
	}
	// The real partition of the Agent's own machine is found.
	for _, m := range sysinfo.LocalMounts() {
		path := resourceMountPath(m.Path)
		if got, err := resourceDiskMount(path, sysinfo.LocalMounts()); err != nil || !samePath(got, path) {
			t.Errorf("mount of %s = %q, %v", path, got, err)
		}
	}
}

// Files of the user are neither overwritten nor deleted, whatever is in the
// manifest.
func TestResourceTuneDiskLeavesForeignFiles(t *testing.T) {
	d, p := newTestDiskTuner(t, 100, 20)
	dir := filepath.Join(p.dir, ballastDirName)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := strings.Repeat("user data ", 10)
	if err := os.WriteFile(ballastFile(dir), []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.set(p.setting(50)); err == nil {
		t.Fatal("took over a file of the user")
	}
	victim := filepath.Join(p.dir, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{dir, victim, p.dir, "relative"} {
		if err := d.manifest.add(ballastEntry{Dir: entry, Mount: p.dir}); err != nil {
			t.Fatal(err)
		}
	}
	d.recover()
	if data, err := os.ReadFile(ballastFile(dir)); err != nil || string(data) != foreign {
		t.Fatalf("file of the user: %q, %v", data, err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal(err)
	}

	// Another file next to the ballast keeps the directory, and only that.
	if err := os.WriteFile(ballastFile(dir), []byte(ballastMagic+"data"), 0o600); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(note, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.recover()
	if _, err := os.Stat(ballastFile(dir)); !os.IsNotExist(err) {
		t.Fatalf("ballast still there: %v", err)
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatal(err)
	}
	if err := d.set(p.setting(50)); err == nil {
		t.Fatal("used a directory with files of the user")
	}

	// A link in place of the directory is not followed.
	outside := filepath.Join(p.dir, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ballastFile(outside), []byte(ballastMagic+"data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := d.set(p.setting(50)); err == nil {
		t.Fatal("followed a link")
	}
	d.recover()
	if _, err := os.Stat(ballastFile(outside)); err != nil {
		t.Fatalf("deleted through a link: %v", err)
	}
}

func TestResourceTuneDiskCheckBallastHeader(t *testing.T) {
	d, p := newTestDiskTuner(t, 100, 20)
	dir := filepath.Join(p.dir, ballastDirName)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Exact-length (14 bytes) and short (1..13 bytes) foreign files are kept.
	for _, sample := range []string{
		"12345678901234", // exact len(ballastMagic) == 14
		"hello",          // 5 bytes
		"X",              // 1 byte
		ballastMagic[:len(ballastMagic)-1] + "X",
	} {
		if err := os.WriteFile(ballastFile(dir), []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.set(p.setting(50)); err == nil {
			t.Fatalf("took over %d-byte foreign file %q", len(sample), sample)
		}
		if err := d.manifest.add(ballastEntry{Dir: dir, Mount: p.dir}); err != nil {
			t.Fatal(err)
		}
		d.recover()
		if data, err := os.ReadFile(ballastFile(dir)); err != nil || string(data) != sample {
			t.Fatalf("foreign file (%d bytes) after recover = %q, %v; want %q", len(sample), data, err, sample)
		}
	}
	// An interrupted prefix of ballastMagic (or 0-byte file) is still cleaned up.
	for _, interrupted := range []string{ballastMagic[:5], ""} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ballastFile(dir), []byte(interrupted), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.manifest.add(ballastEntry{Dir: dir, Mount: p.dir}); err != nil {
			t.Fatal(err)
		}
		if left := d.recover(); left != 0 {
			t.Fatalf("recover interrupted (%d bytes) left %d entries", len(interrupted), left)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("interrupted ballast (%d bytes) still there: %v", len(interrupted), err)
		}
	}
}

func TestResourceTuneDiskWriteStagnationStopsGrowing(t *testing.T) {
	d, p := newTestDiskTuner(t, 100, 20)
	d.interval = time.Hour
	d.preallocate = nil
	var calls atomic.Int64
	d.allocated = func(f *os.File) (uint64, error) {
		calls.Add(1)
		return 4096, nil
	}
	if err := d.set(p.setting(50)); err != nil {
		t.Fatal(err)
	}
	waitTune(t, "stagnation failure to be reported", func() bool {
		_, busy, message := d.latest()
		return !busy && strings.Contains(message, errBallastNoAllocation.Error())
	})
	if got := calls.Load(); got > diskTuneSyncEvery+2 {
		t.Fatalf("wrote %d chunks before stopping on stagnant allocation", got)
	}
	if info, err := os.Stat(p.ballast()); err != nil || info.Size() != int64(len(ballastMagic)) {
		t.Fatalf("file after stagnant write: %v, %v", info, err)
	}
	if err := d.set(proto.ResourceTuneDisk{}); err != nil {
		t.Fatal(err)
	}
}

func TestResourceTuneDiskDrainingProtectsActiveWrite(t *testing.T) {
	c := newTuneConnector(t, NewPaths(t.TempDir()))
	tuner := c.resourceTune
	d := tuner.disk
	_, p1 := newTestDiskTuner(t, 100, 20)
	_, p2 := newTestDiskTuner(t, 100, 20)
	d.usage = func(path string) (sysinfo.MountUsage, bool) {
		p := p1
		if samePath(path, p2.dir) {
			p = p2
		}
		used := p.other.Load()
		if info, err := os.Stat(p.ballast()); err == nil {
			used += fileAllocation(info)
		}
		return sysinfo.MountUsage{Path: p.dir, Total: p.total, Used: used, Available: p.total - used}, true
	}
	d.mountOf = func(path string) (string, error) {
		if strings.HasPrefix(path, p2.dir) {
			return p2.dir, nil
		}
		return p1.dir, nil
	}
	d.minDiskReserveBytes = 4 * mib
	d.interval = 20 * time.Millisecond
	d.stopWait = 30 * time.Millisecond

	started := make(chan struct{})
	unblock := make(chan struct{})
	var blockedOnce atomic.Bool
	d.preallocate = func(f *os.File, offset, length int64) error {
		if samePath(filepath.Dir(filepath.Dir(f.Name())), p1.dir) && blockedOnce.CompareAndSwap(false, true) {
			close(started)
			<-unblock
			return errPreallocateUnsupported
		}
		return preallocateBallast(f, offset, length)
	}

	if err := tuner.apply(proto.ResourceTunePayload{Disk: p1.setting(50)}); err != nil {
		t.Fatal(err)
	}
	<-started

	// Turning off times out while the write is blocked; apply() also runs
	// recoverLocked() right after applyLocked(), which must skip p1 while draining.
	err := tuner.apply(proto.ResourceTunePayload{})
	if err == nil || !strings.Contains(err.Error(), "磁盘写入尚未返回") {
		t.Fatalf("turn off while blocked = %v, want timeout notice", err)
	}
	if left := d.recover(); left != 0 {
		t.Fatalf("recover() counted %d draining entries, want 0", left)
	}
	if _, err := os.Stat(p1.ballast()); err != nil {
		t.Fatalf("recover() deleted p1 ballast while write was still blocked: %v", err)
	}

	// Re-enabling the same path while draining is refused without touching the file.
	err = tuner.apply(proto.ResourceTunePayload{CPU: tuneRange(10, 20), Disk: p1.setting(50)})
	if err == nil || !strings.Contains(err.Error(), "上一次磁盘占位仍在等待系统写入结束") {
		t.Fatalf("re-enable draining dir = %v, want draining refusal", err)
	}
	if st := tuner.status(); st.Active || st.CPU.Enabled || st.Disk.Enabled {
		t.Fatalf("status after refused draining apply = %+v", st)
	}

	// Enabling a different partition p2 succeeds, and p1 finishing its drain does
	// not clobber p2's active state or ballast.
	if err := tuner.apply(proto.ResourceTunePayload{Disk: p2.setting(50)}); err != nil {
		t.Fatalf("enable p2 while p1 draining: %v", err)
	}
	waitTune(t, "p2 ballast to reach 30 MiB", func() bool {
		held, busy, msg := d.latest()
		return !busy && msg == "" && near(held, 30*mib)
	})
	close(unblock)
	waitTune(t, "p1 draining cleanup to remove p1 ballast", func() bool {
		_, err := os.Stat(filepath.Dir(p1.ballast()))
		d.mu.Lock()
		draining := d.isDrainingLocked(filepath.Dir(p1.ballast()))
		d.mu.Unlock()
		return os.IsNotExist(err) && !draining
	})
	if held, _, msg := d.latest(); !near(held, 30*mib) || msg != "" {
		t.Fatalf("p1 drain cleanup clobbered p2 state: held=%d err=%q", held, msg)
	}
	if _, err := os.Stat(p2.ballast()); err != nil {
		t.Fatalf("p2 ballast disappeared: %v", err)
	}

	// Once p1 has finished draining, switching back to p1 works again.
	if err := tuner.apply(proto.ResourceTunePayload{Disk: p1.setting(40)}); err != nil {
		t.Fatalf("re-enable p1 after drain completed: %v", err)
	}
	waitTune(t, "p1 ballast to reach 20 MiB", func() bool {
		held, busy, msg := d.latest()
		return !busy && msg == "" && near(held, 20*mib)
	})
	if err := tuner.apply(proto.ResourceTunePayload{}); err != nil {
		t.Fatal(err)
	}
}

func TestResourceTuneFailedDiskDoesNotEnableCPUOrMemory(t *testing.T) {
	c := newTuneConnector(t, NewPaths(t.TempDir()))
	tuner := c.resourceTune
	_, pBad := newTestDiskTuner(t, 100, 20)
	_, pGood := newTestDiskTuner(t, 100, 20)
	tuner.disk.usage = func(path string) (sysinfo.MountUsage, bool) {
		p := pGood
		if samePath(path, pBad.dir) {
			p = pBad
		}
		used := p.other.Load()
		if info, err := os.Stat(p.ballast()); err == nil {
			used += fileAllocation(info)
		}
		return sysinfo.MountUsage{Path: p.dir, Total: p.total, Used: used, Available: p.total - used}, true
	}
	tuner.disk.mountOf = func(path string) (string, error) {
		if strings.HasPrefix(path, pBad.dir) {
			return pBad.dir, nil
		}
		return pGood.dir, nil
	}
	tuner.disk.minDiskReserveBytes = 4 * mib
	tuner.disk.interval = 20 * time.Millisecond
	tuner.mem.read = func(held uint64) memReading {
		return memReading{total: 2048 * mib, used: 400*mib + held, held: held, resident: held}
	}

	// Put a foreign file inside pBad's .jp_res_cache so d.set(pBad) fails in create().
	badCache := filepath.Join(pBad.dir, ballastDirName)
	if err := os.Mkdir(badCache, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badCache, "foreign.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. From all-off: failing Disk must leave CPU, Memory and timer completely off.
	err := tuner.apply(proto.ResourceTunePayload{
		CPU:             tuneRange(30, 40),
		Memory:          tuneRange(25, 25),
		Disk:            pBad.setting(50),
		DurationMinutes: 30,
	})
	if err == nil {
		t.Fatal("expected disk setup failure")
	}
	st := tuner.status()
	if st.Active || st.CPU.Enabled || st.Memory.Enabled || st.Disk.Enabled || st.DurationMinutes != 0 || st.RemainingSec != 0 || st.SelfMemBytes != 0 {
		t.Fatalf("partial activation after failed disk apply: %+v", st)
	}

	// 2. From Disk-only active with a timer: switching to pBad halts pGood and fails,
	// so Disk becomes off and the timer/deadline are cleared without starting CPU/Memory.
	if err := tuner.apply(proto.ResourceTunePayload{Disk: pGood.setting(50), DurationMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	err = tuner.apply(proto.ResourceTunePayload{
		CPU:             tuneRange(30, 40),
		Memory:          tuneRange(25, 25),
		Disk:            pBad.setting(50),
		DurationMinutes: 60,
	})
	if err == nil {
		t.Fatal("expected disk switch failure")
	}
	st = tuner.status()
	if st.Active || st.CPU.Enabled || st.Memory.Enabled || st.Disk.Enabled || st.DurationMinutes != 0 || st.RemainingSec != 0 {
		t.Fatalf("status after failed disk-only switch: %+v", st)
	}

	// 3. From CPU + pGood active: failed switch to pBad keeps existing CPU & timer,
	// clears Disk (since pGood was halted), and does not start new Memory or new CPU range.
	if err := tuner.apply(proto.ResourceTunePayload{CPU: tuneRange(10, 15), Disk: pGood.setting(50), DurationMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	err = tuner.apply(proto.ResourceTunePayload{
		CPU:             tuneRange(50, 60),
		Memory:          tuneRange(25, 25),
		Disk:            pBad.setting(50),
		DurationMinutes: 120,
	})
	if err == nil {
		t.Fatal("expected disk switch failure")
	}
	st = tuner.status()
	if !st.Active || st.CPU != tuneRange(10, 15) || st.Memory.Enabled || st.Disk.Enabled || st.DurationMinutes != 30 || st.RemainingSec <= 0 {
		t.Fatalf("status after failed switch with active CPU: %+v", st)
	}
}

// After an unmount the same path belongs to another partition: the ballast
// stays in the manifest until its disk is back.
func TestResourceTuneDiskWaitsForItsPartition(t *testing.T) {
	d, p := newTestDiskTuner(t, 100, 20)
	dir := filepath.Join(p.dir, ballastDirName)
	if err := d.manifest.add(ballastEntry{Dir: dir, Mount: p.dir}); err != nil {
		t.Fatal(err)
	}
	d.mountOf = func(string) (string, error) { return string(filepath.Separator), nil }
	if left := d.recover(); left != 1 {
		t.Fatalf("%d entries left while the disk is away, want 1", left)
	}
	p.attach(d)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ballastFile(dir), []byte(ballastMagic+"data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if left := d.recover(); left != 0 {
		t.Fatalf("%d entries left after the disk came back", left)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory still there: %v", err)
	}
}

func newTuneConnector(t *testing.T, paths Paths) *Connector {
	t.Helper()
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{ServerURL: "ws://127.0.0.1:1", Token: "test-token"}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.resourceTune.shutdown)
	return c
}

func tuneRequest(c *Connector, action string, payload any) (proto.ResourceTuneStatus, error) {
	var st proto.ResourceTuneStatus
	raw, err := json.Marshal(payload)
	if err != nil {
		return st, err
	}
	data, err := c.handle(&proto.Message{Action: action, Payload: raw})
	if err == nil {
		err = json.Unmarshal(data, &st)
	}
	return st, err
}

func TestResourceTuneEndsWithTheAgent(t *testing.T) {
	paths := NewPaths(t.TempDir())
	first := newTuneConnector(t, paths)
	if !first.nodeInfo(true).ResourceTune {
		t.Fatal("capability is not reported")
	}
	_, p := newTestDiskTuner(t, 100, 20)
	p.attach(first.resourceTune.disk)
	if _, err := tuneRequest(first, proto.ActionResourceTuneSet, proto.ResourceTunePayload{Disk: p.setting(90)}); err == nil {
		t.Fatal("accepted a target above the limit")
	}
	st, err := tuneRequest(first, proto.ActionResourceTuneSet, proto.ResourceTunePayload{CPU: tuneRange(1, 2), Disk: p.setting(50)})
	if err != nil || !st.Active || !st.CPU.Enabled || !st.Disk.Enabled || st.RemainingSec != 0 || st.NumCPU != runtime.NumCPU() || st.MemTotal == 0 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	waitTune(t, "the ballast", func() bool { held, busy, _ := first.resourceTune.disk.latest(); return !busy && near(held, 30*mib) })

	// Killed: what was on disk stays, and nothing ran to clean it up.
	manifest, err := os.ReadFile(first.resourceTune.disk.manifest.path)
	if err != nil {
		t.Fatal(err)
	}
	ballast, err := os.ReadFile(p.ballast())
	if err != nil {
		t.Fatal(err)
	}
	first.Stop()
	if _, err := os.Stat(filepath.Dir(p.ballast())); !os.IsNotExist(err) {
		t.Fatalf("Stop left the ballast: %v", err)
	}
	if _, err := tuneRequest(first, proto.ActionResourceTuneSet, proto.ResourceTunePayload{CPU: tuneRange(1, 2)}); err == nil {
		t.Fatal("a stopped Agent accepted a target")
	}
	if err := os.Mkdir(filepath.Dir(p.ballast()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.ballast(), ballast, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.Base, "resource_ballast_cleanup.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}

	second := newTuneConnector(t, paths)
	if _, err := os.Stat(filepath.Dir(p.ballast())); !os.IsNotExist(err) {
		t.Fatalf("ballast survived the restart: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Base, "resource_ballast_cleanup.json")); !os.IsNotExist(err) {
		t.Fatalf("manifest survived the restart: %v", err)
	}
	st, err = tuneRequest(second, proto.ActionResourceTuneGet, nil)
	if err != nil || st.Active || st.ResourceTunePayload != (proto.ResourceTunePayload{}) || st.SelfMemBytes != 0 || st.SelfDiskBytes != 0 {
		t.Fatalf("status after the restart = %+v, %v", st, err)
	}
}

func TestResourceTuneExpires(t *testing.T) {
	c := newTuneConnector(t, NewPaths(t.TempDir()))
	tuner := c.resourceTune
	_, p := newTestDiskTuner(t, 100, 20)
	p.attach(tuner.disk)
	tuner.mem.read = func(held uint64) memReading {
		return memReading{total: 2048 * mib, used: 400*mib + held, held: held, resident: held}
	}
	setting := proto.ResourceTunePayload{CPU: tuneRange(1, 2), Memory: tuneRange(25, 25), Disk: p.setting(50), DurationMinutes: 1}
	st, err := tuneRequest(c, proto.ActionResourceTuneSet, setting)
	if err != nil || st.RemainingSec < 55 || st.RemainingSec > 60 || st.DurationMinutes != 1 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	waitTune(t, "memory and disk", func() bool {
		held, _ := tuner.mem.latest()
		disk, busy, _ := tuner.disk.latest()
		return held == 112*mib && !busy && near(disk, 30*mib)
	})
	// A timer of an earlier setting must not end a later one.
	tuner.opMu.Lock()
	tuner.expireAfterLocked(time.Millisecond)
	if err := tuner.applyLocked(setting); err != nil {
		t.Fatal(err)
	}
	tuner.opMu.Unlock()
	time.Sleep(50 * time.Millisecond)
	if !tuner.status().Active {
		t.Fatal("an outdated timer turned everything off")
	}
	tuner.opMu.Lock()
	tuner.expireAfterLocked(10 * time.Millisecond)
	tuner.opMu.Unlock()
	waitTune(t, "the setting to expire", func() bool { tuner.mu.Lock(); defer tuner.mu.Unlock(); return !tuner.setting.CPU.Enabled })
	st = tuner.status()
	if st.Active || st.RemainingSec != 0 || st.DurationMinutes != 0 || st.SelfMemBytes != 0 || st.SelfDiskBytes != 0 {
		t.Fatalf("status after expiry = %+v", st)
	}
	if _, err := os.Stat(filepath.Dir(p.ballast())); !os.IsNotExist(err) {
		t.Fatalf("ballast left after expiry: %v", err)
	}
}
