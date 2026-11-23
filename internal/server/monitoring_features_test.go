package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
)

func statusJSON(t *testing.T, services ...proto.ServiceStatus) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(services)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func boolPtr(v bool) *bool { return &v }

func eventKinds(events []serverEvent) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.Kind)
	}
	return out
}

func TestEventStoreServiceTransitions(t *testing.T) {
	store := newEventStore("")
	clock := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }
	healthy := proto.ServiceStatus{Name: "app", State: proto.StateRunning, Healthy: boolPtr(true)}
	store.servicesChanged("n", "node", statusJSON(t, healthy))
	if len(store.events) != 0 {
		t.Fatalf("baseline snapshot produced events: %v", eventKinds(store.events))
	}
	crashed := healthy
	crashed.Restarts = 1
	store.servicesChanged("n", "node", statusJSON(t, crashed))
	crashed.Restarts = 2 // within the spacing window: no second event
	store.servicesChanged("n", "node", statusJSON(t, crashed))
	unhealthy := crashed
	unhealthy.Healthy = boolPtr(false)
	store.servicesChanged("n", "node", statusJSON(t, unhealthy))
	failed := unhealthy
	failed.State, failed.LastError = proto.StateFailed, "exit status 1"
	store.servicesChanged("n", "node", statusJSON(t, failed))
	recovered := proto.ServiceStatus{Name: "app", State: proto.StateRunning, Healthy: boolPtr(true), Restarts: 3}
	clock = clock.Add(restartEventSpacing)
	store.servicesChanged("n", "node", statusJSON(t, recovered))
	got := strings.Join(eventKinds(store.events), ",")
	if got != "service_restarted,health_failed,service_failed,service_restarted,health_recovered" {
		t.Fatalf("events = %s", got)
	}
	if !strings.Contains(store.events[2].Message, "exit status 1") || store.events[2].Level != "critical" {
		t.Fatalf("failed event = %+v", store.events[2])
	}
}

func TestEventStoreNodeOfflineNeedsSustainedOutage(t *testing.T) {
	store := newEventStore("")
	store.offlineDelay = 20 * time.Millisecond
	var mu sync.Mutex
	online := map[string]bool{}
	store.online = func(id string) bool { mu.Lock(); defer mu.Unlock(); return online[id] }

	store.nodeDisconnected("flappy", "Flappy")
	mu.Lock()
	online["flappy"] = true
	mu.Unlock()
	store.nodeConnected("flappy", "Flappy")
	store.nodeDisconnected("down", "Down")
	time.Sleep(100 * time.Millisecond)
	store.nodeConnected("down", "Down")

	store.mu.Lock()
	got := strings.Join(eventKinds(store.events), ",")
	store.mu.Unlock()
	if got != "node_offline,node_online" || store.events[0].Node != "down" {
		t.Fatalf("events = %s (%+v)", got, store.events)
	}
}

func TestEventStoreDiskThresholdsAndAck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.json")
	store := newEventStore(path)
	for _, used := range []float64{50, 91, 92, 96, 97, 80} {
		store.diskSample("n", "node", used)
	}
	got := strings.Join(eventKinds(store.events), ",")
	if got != "disk_high,disk_high,disk_recovered" || store.events[1].Level != "critical" {
		t.Fatalf("disk events = %s", got)
	}
	visibleAll := func(serverEvent) bool { return true }
	if _, pending := store.list(10, visibleAll); pending != 2 {
		t.Fatalf("pending = %d, want 2 (info events need no ack)", pending)
	}
	if n := store.ack([]string{store.events[0].ID}, false, "ops", func(e serverEvent) bool { return false }); n != 0 {
		t.Fatal("acked an event the account cannot see")
	}
	if n := store.ack(nil, true, "ops", visibleAll); n != 2 {
		t.Fatalf("ack all = %d", n)
	}
	if err := store.flush(); err != nil {
		t.Fatal(err)
	}
	reloaded := newEventStore(path)
	if len(reloaded.events) != 3 || reloaded.events[0].AckedBy != "ops" || reloaded.events[0].AckedAt == nil {
		t.Fatalf("reloaded events = %+v", reloaded.events)
	}
}

func TestMetricsStoreAppendQueryAndPrune(t *testing.T) {
	store := newMetricsStore(t.TempDir())
	now := time.Now()
	store.now = func() time.Time { return now }
	cpu := 12.5
	for i := 0; i < 120; i++ {
		at := now.Add(-time.Duration(120-i) * time.Minute)
		sample := metricSample{T: at.Unix(), CPU: float64(i), Mem: 40, Disk: float64(i % 7), Services: map[string]serviceSample{"app": {Mem: 1000, CPU: &cpu}}}
		if err := store.append("node-1", sample); err != nil {
			t.Fatal(err)
		}
	}
	points, step, err := store.query("node-1", now.Add(-time.Hour), metricsMaxPoints)
	if err != nil || step != 60 || len(points) < 59 || len(points) > 61 {
		t.Fatalf("1h query: %d points, step %d, %v", len(points), step, err)
	}
	coarse, step, err := store.query("node-1", now.Add(-3*time.Hour), 6)
	if err != nil || step != 1800 || len(coarse) > 7 || len(coarse) < 4 {
		t.Fatalf("downsampled query: %d points, step %d, %v", len(coarse), step, err)
	}
	for _, p := range coarse {
		if p.Disk > 6 || p.Services["app"].Mem != 1000 || p.CPU < 0 {
			t.Fatalf("bad aggregate %+v", p)
		}
	}
	if _, _, err := store.query("../etc", now.Add(-time.Hour), 10); err == nil {
		t.Fatal("query accepted a path-like node ID")
	}
	if err := store.append("../etc", metricSample{T: now.Unix()}); err == nil {
		t.Fatal("append accepted a path-like node ID")
	}
	old := filepath.Join(store.dir, "node-1", now.AddDate(0, 0, -30).Format("20060102")+".jsonl")
	if err := os.WriteFile(old, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store.prune()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("prune kept a day file past retention")
	}
}

func TestSampleFromSysInfoUsesRunningServices(t *testing.T) {
	cpu := 3.0
	services := []proto.ServiceStatus{{Name: "a", State: proto.StateRunning, MemRSS: 5, CPUPercent: &cpu}, {Name: "b", State: proto.StateStopped, MemRSS: 9}}
	raw, _ := json.Marshal(services)
	sample := sampleFromSysInfo(time.Unix(100, 0), sysinfoFixture(), raw)
	if sample.Mem != 25 || sample.Disk != 50 || sample.CPU != 7 || len(sample.Services) != 1 || sample.Services["a"].Mem != 5 {
		t.Fatalf("sample = %+v", sample)
	}
}

// releaseTestServer wires an apiServer to a fake node answering rollbacks.
func releaseTestServer(t *testing.T) (*apiServer, *[]proto.RollbackPayload) {
	t.Helper()
	hub := NewHub("token", NewPaths(t.TempDir()).NodesFile())
	var mu sync.Mutex
	var calls []proto.RollbackPayload
	for _, id := range []string{"n1", "n2"} {
		conn := &agentConn{pending: map[string]chan *proto.Message{}}
		conn.writeFn = func(m *proto.Message) error {
			if m.Action == proto.ActionRollback {
				var p proto.RollbackPayload
				_ = json.Unmarshal(m.Payload, &p)
				mu.Lock()
				calls = append(calls, p)
				mu.Unlock()
			}
			go func() {
				conn.pendingMu.Lock()
				ch := conn.pending[m.ID]
				delete(conn.pending, m.ID)
				conn.pendingMu.Unlock()
				if ch != nil {
					ch <- &proto.Message{OK: true, Data: json.RawMessage(`[]`)}
				}
			}()
			return nil
		}
		hub.nodes[id] = &nodeEntry{info: proto.NodeInfo{ID: id, Name: id}, conn: conn}
	}
	return &apiServer{hub: hub, paths: NewPaths(t.TempDir()), releases: newReleaseStore(filepath.Join(t.TempDir(), "releases.json"))}, &calls
}

func TestReleaseRecordAndBatchRollback(t *testing.T) {
	a, calls := releaseTestServer(t)
	upload := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/nodes/n1/services/app/jar", nil), principal{Username: "dev", Role: "admin"})
	a.recordRelease(upload, "app", "app-2.0.jar", "abc", "", 42, []map[string]any{
		{"node": "n1", "node_name": "n1", "ok": true, "backup": "20261122-100000.jar"},
		{"node": "n2", "node_name": "n2", "ok": false, "error": "disk full"},
	})
	list := httptest.NewRecorder()
	a.handleReleases(list, withPrincipal(httptest.NewRequest(http.MethodGet, "/api/releases?service=app", nil), principal{Role: "admin"}))
	var listed struct{ Releases []releaseRecord }
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil || len(listed.Releases) != 1 || listed.Releases[0].File != "app-2.0.jar" || listed.Releases[0].User != "dev" {
		t.Fatalf("list = %s", list.Body.String())
	}
	id := listed.Releases[0].ID
	w := httptest.NewRecorder()
	a.handleReleases(w, withPrincipal(httptest.NewRequest(http.MethodPost, "/api/releases/"+id+"/rollback", nil), principal{Role: "admin", Username: "ops"}))
	var result struct{ Results []releaseTarget }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Results) != 2 {
		t.Fatalf("rollback = %d %s", w.Code, w.Body.String())
	}
	if !result.Results[0].OK || !result.Results[1].Skipped {
		t.Fatalf("results = %+v", result.Results)
	}
	if len(*calls) != 1 || (*calls)[0].File != "20261122-100000.jar" {
		t.Fatalf("rollback calls = %+v", *calls)
	}
	again := httptest.NewRecorder()
	a.handleReleases(again, withPrincipal(httptest.NewRequest(http.MethodPost, "/api/releases/"+id+"/rollback", nil), principal{Role: "admin"}))
	if again.Code != http.StatusConflict {
		t.Fatalf("second rollback = %d", again.Code)
	}
	reloaded := newReleaseStore(a.releases.path)
	if record, ok := reloaded.get(id); !ok || record.Rollback == nil || record.Rollback.User != "ops" {
		t.Fatalf("rollback not persisted: %+v", record)
	}
}

func TestServerBackupRoundTripAndValidation(t *testing.T) {
	source := t.TempDir()
	files := map[string]string{"server.yaml": "token: tok123\nlisten_addr: 127.0.0.1:7700\n", "users.json": `{"users":[]}`, "nodes.json": `[]`}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "audit.log"), []byte("not backed up"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	written, err := WriteServerBackup(source, &buf)
	if err != nil || len(written) != 3 {
		t.Fatalf("backup wrote %v, %v", written, err)
	}
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "users.json"), []byte(`{"users":["old"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, pendingRestoreName), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := ApplyPendingRestore(target)
	if err != nil || len(restored) != 3 {
		t.Fatalf("restore = %v, %v", restored, err)
	}
	for name, content := range files {
		if got, _ := os.ReadFile(filepath.Join(target, name)); string(got) != content {
			t.Fatalf("%s = %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(target, pendingRestoreName)); !os.IsNotExist(err) {
		t.Fatal("pending restore was not removed")
	}
	safety, _ := filepath.Glob(filepath.Join(target, "backups", "pre-restore-*.zip"))
	if len(safety) != 1 {
		t.Fatal("previous state was not saved before restore")
	}
	previous, _ := os.ReadFile(safety[0])
	prior, err := readServerBackup(previous)
	if err != nil || string(prior["users.json"]) != `{"users":["old"]}` {
		t.Fatalf("safety backup = %v, %v", prior, err)
	}

	bad := func(entries map[string]string) []byte {
		var out bytes.Buffer
		zw := zip.NewWriter(&out)
		for name, content := range entries {
			w, _ := zw.Create(name)
			w.Write([]byte(content))
		}
		zw.Close()
		return out.Bytes()
	}
	manifest := `{"product":"jarpilot-server"}`
	for name, archive := range map[string][]byte{
		"unknown file":  bad(map[string]string{serverBackupManifest: manifest, "../evil.sh": "x"}),
		"no manifest":   bad(map[string]string{"users.json": "{}"}),
		"invalid json":  bad(map[string]string{serverBackupManifest: manifest, "users.json": "{"}),
		"missing token": bad(map[string]string{serverBackupManifest: manifest, "server.yaml": "listen_addr: x\n"}),
		"not a zip":     []byte("hello"),
	} {
		if _, err := readServerBackup(archive); err == nil {
			t.Errorf("%s: backup accepted", name)
		}
	}
}

func TestServerBackupRequiresAdmin(t *testing.T) {
	a := &apiServer{paths: NewPaths(t.TempDir())}
	for _, role := range []string{"manager", "operator", "viewer"} {
		w := httptest.NewRecorder()
		a.handleServerBackup(w, withPrincipal(httptest.NewRequest(http.MethodGet, "/api/server/backup", nil), principal{Role: role}))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s downloaded a backup: %d", role, w.Code)
		}
	}
}

func sysinfoFixture() sysinfo.Info {
	return sysinfo.Info{CPUPercent: 7, MemTotal: 400, MemUsed: 100, DiskTotal: 10, DiskUsed: 5}
}
