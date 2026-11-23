package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
)

const (
	metricsInterval      = time.Minute
	metricsRetentionDays = 7
	metricsMaxPoints     = 360
	metricsCallTimeout   = 20 * time.Second
	metricsParallel      = 8
)

var metricsNodeIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// metricSample is one minute of machine and service resource usage.
type metricSample struct {
	T        int64                    `json:"t"`             // Unix seconds
	CPU      float64                  `json:"cpu"`           // percent, -1 when unknown
	Mem      float64                  `json:"mem"`           // used percent
	Disk     float64                  `json:"disk"`          // used percent of the Agent data-directory disk
	Services map[string]serviceSample `json:"svc,omitempty"` // running services only
}

type serviceSample struct {
	Mem uint64   `json:"mem,omitempty"`
	CPU *float64 `json:"cpu,omitempty"`
}

// metricsStore appends samples to <dir>/<node>/<YYYYMMDD>.jsonl and keeps
// metricsRetentionDays of history. Files are append-only; queries downsample.
type metricsStore struct {
	dir string
	mu  sync.Mutex
	now func() time.Time
}

func newMetricsStore(dir string) *metricsStore { return &metricsStore{dir: dir, now: time.Now} }

func (m *metricsStore) append(nodeID string, sample metricSample) error {
	if !metricsNodeIDRe.MatchString(nodeID) {
		return fmt.Errorf("节点 ID 不适合作为监控目录名")
	}
	line, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	day := time.Unix(sample.T, 0).Format("20060102")
	dir := filepath.Join(m.dir, nodeID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, day+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// prune removes day files older than the retention window.
func (m *metricsStore) prune() {
	cutoff := m.now().AddDate(0, 0, -metricsRetentionDays-1).Format("20060102")
	m.mu.Lock()
	defer m.mu.Unlock()
	nodes, _ := os.ReadDir(m.dir)
	for _, node := range nodes {
		if !node.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(m.dir, node.Name()))
		for _, file := range files {
			name := strings.TrimSuffix(file.Name(), ".jsonl")
			if len(name) == 8 && name < cutoff {
				_ = os.Remove(filepath.Join(m.dir, node.Name(), file.Name()))
			}
		}
	}
}

// query returns samples newer than since, averaged into at most maxPoints
// buckets (disk uses the bucket maximum so short peaks stay visible).
func (m *metricsStore) query(nodeID string, since time.Time, maxPoints int) ([]metricSample, int64, error) {
	if !metricsNodeIDRe.MatchString(nodeID) {
		return nil, 0, fmt.Errorf("节点 ID 无效")
	}
	var days []string
	seen := map[string]bool{}
	for t := since.Add(-24 * time.Hour); !t.After(m.now().Add(12 * time.Hour)); t = t.Add(6 * time.Hour) {
		if day := t.Format("20060102"); !seen[day] {
			seen[day] = true
			days = append(days, day)
		}
	}
	var samples []metricSample
	for _, day := range days {
		f, err := os.Open(filepath.Join(m.dir, nodeID, day+".jsonl"))
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			var sample metricSample
			if json.Unmarshal(scanner.Bytes(), &sample) == nil && sample.T >= since.Unix() {
				samples = append(samples, sample)
			}
		}
		f.Close()
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].T < samples[j].T })
	span := m.now().Unix() - since.Unix()
	bucket := span / int64(maxPoints)
	if bucket < int64(metricsInterval/time.Second) {
		return samples, int64(metricsInterval / time.Second), nil
	}
	return downsample(samples, bucket), bucket, nil
}

func downsample(samples []metricSample, bucket int64) []metricSample {
	var out []metricSample
	for i := 0; i < len(samples); {
		start := samples[i].T - samples[i].T%bucket
		var agg metricSample
		agg.T = start
		cpuCount, n := 0, 0
		svcMem := map[string]uint64{}
		svcCPU := map[string]float64{}
		svcCount := map[string]int{}
		for ; i < len(samples) && samples[i].T-samples[i].T%bucket == start; i++ {
			s := samples[i]
			n++
			if s.CPU >= 0 {
				agg.CPU += s.CPU
				cpuCount++
			}
			agg.Mem += s.Mem
			if s.Disk > agg.Disk {
				agg.Disk = s.Disk
			}
			for name, svc := range s.Services {
				svcMem[name] += svc.Mem
				svcCount[name]++
				if svc.CPU != nil {
					svcCPU[name] += *svc.CPU
				}
			}
		}
		if cpuCount > 0 {
			agg.CPU /= float64(cpuCount)
		} else {
			agg.CPU = -1
		}
		agg.Mem /= float64(n)
		if len(svcCount) > 0 {
			agg.Services = make(map[string]serviceSample, len(svcCount))
			for name, count := range svcCount {
				cpu := svcCPU[name] / float64(count)
				agg.Services[name] = serviceSample{Mem: svcMem[name] / uint64(count), CPU: &cpu}
			}
		}
		out = append(out, agg)
	}
	return out
}

// sampleFromSysInfo converts an Agent sysinfo reply plus the latest service
// status into one sample.
func sampleFromSysInfo(at time.Time, info sysinfo.Info, services json.RawMessage) metricSample {
	sample := metricSample{T: at.Unix(), CPU: info.CPUPercent}
	if info.MemTotal > 0 {
		sample.Mem = float64(info.MemUsed) * 100 / float64(info.MemTotal)
	}
	if info.DiskTotal > 0 {
		sample.Disk = float64(info.DiskUsed) * 100 / float64(info.DiskTotal)
	}
	var list []proto.ServiceStatus
	if json.Unmarshal(services, &list) == nil {
		for _, svc := range list {
			if svc.State != proto.StateRunning {
				continue
			}
			if sample.Services == nil {
				sample.Services = map[string]serviceSample{}
			}
			sample.Services[svc.Name] = serviceSample{Mem: svc.MemRSS, CPU: svc.CPUPercent}
		}
	}
	return sample
}

// onlineNodeSnapshot lists connected nodes with their latest service status.
func (h *Hub) onlineNodeSnapshot() map[string]json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]json.RawMessage{}
	for id, e := range h.nodes {
		if e.conn != nil {
			out[id] = e.services
		}
	}
	return out
}

// sampleOnce collects one sample from every online node in parallel.
func (a *apiServer) sampleOnce() {
	now := time.Now()
	sem := make(chan struct{}, metricsParallel)
	var wg sync.WaitGroup
	for nodeID, services := range a.hub.onlineNodeSnapshot() {
		wg.Add(1)
		sem <- struct{}{}
		go func(nodeID string, services json.RawMessage) {
			defer wg.Done()
			defer func() { <-sem }()
			data, err := a.hub.CallT(nodeID, proto.ActionSysInfo, "", nil, metricsCallTimeout)
			if err != nil {
				return
			}
			var info sysinfo.Info
			if json.Unmarshal(data, &info) != nil {
				return
			}
			sample := sampleFromSysInfo(now, info, services)
			if err := a.metrics.append(nodeID, sample); err != nil {
				log.Printf("保存节点 %s 监控采样失败: %v", nodeID, err)
			}
			if info.DiskTotal > 0 {
				a.events.diskSample(nodeID, a.hub.NodeLabel(nodeID), sample.Disk)
			}
		}(nodeID, services)
	}
	wg.Wait()
}

func (a *apiServer) runSampler(stop <-chan struct{}) {
	ticker := time.NewTicker(metricsInterval)
	defer ticker.Stop()
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	a.metrics.prune()
	for {
		select {
		case <-stop:
			return
		case <-prune.C:
			a.metrics.prune()
		case <-ticker.C:
			a.sampleOnce()
		}
	}
}

var metricRanges = map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour}

// GET /api/nodes/{id}/metrics?range=1h|6h|24h|7d
func (a *apiServer) handleNodeMetrics(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
		return
	}
	window, ok := metricRanges[r.URL.Query().Get("range")]
	if !ok {
		window = 24 * time.Hour
	}
	points, step, err := a.metrics.query(nodeID, time.Now().Add(-window), metricsMaxPoints)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if points == nil {
		points = []metricSample{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"points": points, "step": step, "interval": int64(metricsInterval / time.Second)})
}
