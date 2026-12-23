package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/spec"
)

var (
	timesOld    = time.Date(2021, 3, 4, 5, 6, 7, 0, time.Local)
	timesMiddle = time.Date(2022, 6, 7, 8, 9, 10, 0, time.Local)
	timesNew    = time.Date(2023, 9, 10, 11, 12, 13, 0, time.Local)
)

func setTimes(t *testing.T, at time.Time, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

// webTree creates root/index.html and root/assets/app.js, all dated old.
func webTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	webTestWrite(t, root, "index.html", "home")
	webTestWrite(t, root, "assets/app.js", "app")
	setTimes(t, timesOld, filepath.Join(root, "index.html"), filepath.Join(root, "assets", "app.js"), filepath.Join(root, "assets"), root)
	return root
}

// ageTree dates everything under root (root included) old.
func ageTree(t *testing.T, root string) {
	t.Helper()
	var dirs []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		return os.Chtimes(path, timesOld, timesOld)
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		setTimes(t, timesOld, dirs[i])
	}
}

func serviceStatus(t *testing.T, c *Connector, name string) Status {
	t.Helper()
	sup, err := c.mgr.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	return sup.Status()
}

func TestServiceUpdateTimesJarAndWebDirs(t *testing.T) {
	first, second := webTree(t), webTree(t)
	setTimes(t, timesMiddle, filepath.Join(second, "assets", "app.js"))
	missing := filepath.Join(t.TempDir(), "gone")
	spec := testSpec(t, first, second, missing)
	setTimes(t, timesNew, spec.JarPath)
	c := testConnector(t, spec)

	st := serviceStatus(t, c, "app")
	if st.BackendUpdatedAt != timesNew.UnixMilli() {
		t.Fatalf("backend time = %d, want %d", st.BackendUpdatedAt, timesNew.UnixMilli())
	}
	if st.FrontendUpdatedAt != timesMiddle.UnixMilli() {
		t.Fatalf("frontend time = %d, want the newest directory %d", st.FrontendUpdatedAt, timesMiddle.UnixMilli())
	}
	want := map[string]int64{first: timesOld.UnixMilli(), second: timesMiddle.UnixMilli()}
	if len(st.WebUpdatedAt) != 2 || st.WebUpdatedAt[first] != want[first] || st.WebUpdatedAt[second] != want[second] {
		t.Fatalf("web times = %v, want %v (missing directory left out)", st.WebUpdatedAt, want)
	}
	data, _ := json.Marshal(st)
	var decoded map[string]any
	_ = json.Unmarshal(data, &decoded)
	if decoded["backend_updated_at"] == nil || decoded["frontend_updated_at"] == nil || decoded["web_updated_at"] == nil {
		t.Fatalf("times missing from JSON: %s", data)
	}

	// A missing JAR reports no backend time.
	if err := os.Remove(spec.JarPath); err != nil {
		t.Fatal(err)
	}
	if st := serviceStatus(t, c, "app"); st.BackendUpdatedAt != 0 {
		t.Fatalf("missing JAR reported %d", st.BackendUpdatedAt)
	}
}

func TestServiceUpdateTimesFrontendOnlyAndNoWebDirs(t *testing.T) {
	root := webTree(t)
	c := testConnector(t, &ServiceSpec{Name: "site", FrontendOnly: true, WebDirs: []string{root}})
	st := serviceStatus(t, c, "site")
	if st.BackendUpdatedAt != 0 || st.FrontendUpdatedAt != timesOld.UnixMilli() || st.WebUpdatedAt[root] != timesOld.UnixMilli() {
		t.Fatalf("frontend-only times: %+v", st)
	}

	c = testConnector(t, testSpec(t))
	st = serviceStatus(t, c, "app")
	data, _ := json.Marshal(st)
	if st.BackendUpdatedAt == 0 || st.FrontendUpdatedAt != 0 || st.WebUpdatedAt != nil {
		t.Fatalf("service without web_dirs: %s", data)
	}
}

func TestServiceUpdateTimesExecAndContainer(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "redis-server")
	webTestWrite(t, dir, "bin/redis-server", "#!/bin/sh\n")
	setTimes(t, timesMiddle, bin)
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	cases := []struct {
		name string
		spec *ServiceSpec
		want int64
	}{
		{"absolute", &ServiceSpec{Name: "a", Exec: []string{bin, "--port", "6379"}}, timesMiddle.UnixMilli()},
		{"relative to workdir", &ServiceSpec{Name: "b", WorkDir: dir, Exec: []string{filepath.Join("bin", "redis-server")}}, timesMiddle.UnixMilli()},
		{"bare name not searched in PATH", &ServiceSpec{Name: "c", WorkDir: dir, Exec: []string{"sh", "-c", "true"}}, 0},
		{"relative workdir ignored", &ServiceSpec{Name: "d", WorkDir: "rel", Exec: []string{"bin/redis-server"}}, 0},
		{"directory ignored", &ServiceSpec{Name: "e", Exec: []string{dir}}, 0},
	}
	for _, tc := range cases {
		if got := NewSupervisor(tc.spec, cfg, paths).Status().BackendUpdatedAt; got != tc.want {
			t.Errorf("%s: backend time = %d, want %d", tc.name, got, tc.want)
		}
	}

	containerSpec := &ServiceSpec{Name: "db", Kind: spec.KindContainer, Container: &spec.Container{Image: "postgres:16"}}
	sup := NewSupervisor(containerSpec, cfg, paths)
	if got := sup.Status().BackendUpdatedAt; got != 0 {
		t.Fatalf("container without saved configuration reported %d", got)
	}
	config := filepath.Join(paths.ServicesDir(), "db.yaml")
	if err := os.WriteFile(config, []byte("name: db\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	setTimes(t, timesNew, config)
	if got := sup.Status().BackendUpdatedAt; got != timesNew.UnixMilli() {
		t.Fatalf("container backend time = %d, want %d", got, timesNew.UnixMilli())
	}
}

func TestServiceUpdateTimesSkipLinksAndTemporaryNames(t *testing.T) {
	root := webTree(t)
	outside := t.TempDir()
	webTestWrite(t, outside, "secret.js", "x")
	setTimes(t, timesNew, filepath.Join(outside, "secret.js"), outside)
	for _, name := range []string{".jpup.zip", "assets/app.js.jptmp", ".jarpilot-web-next-1/index.html", ".web-backup-1.tmp"} {
		webTestWrite(t, root, name, "temp")
		setTimes(t, timesNew, filepath.Join(root, filepath.FromSlash(name)))
	}
	setTimes(t, timesNew, filepath.Join(root, ".jarpilot-web-next-1"))
	linked := false
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(root, "linked-dir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "secret.js"), filepath.Join(root, "assets", "linked.js")); err != nil {
			t.Fatal(err)
		}
		linked = true
	}
	setTimes(t, timesOld, filepath.Join(root, "assets"), root)
	c := testConnector(t, &ServiceSpec{Name: "site", FrontendOnly: true, WebDirs: []string{root}})
	if st := serviceStatus(t, c, "site"); st.FrontendUpdatedAt != timesOld.UnixMilli() {
		t.Fatalf("frontend time = %d, want %d (links followed=%v or temporary files counted)", st.FrontendUpdatedAt, timesOld.UnixMilli(), linked)
	}

	// A web root that is itself a link is not looked into.
	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "web")
		if err := os.Symlink(root, link); err != nil {
			t.Fatal(err)
		}
		c := testConnector(t, &ServiceSpec{Name: "site", FrontendOnly: true, WebDirs: []string{link}})
		if st := serviceStatus(t, c, "site"); st.FrontendUpdatedAt != 0 || st.WebUpdatedAt != nil {
			t.Fatalf("linked web root reported %+v", st)
		}
	}
}

func TestServiceUpdateTimesScanIsBounded(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 5; i++ {
		path := filepath.Join(root, fmt.Sprintf("f%d.js", i))
		webTestWrite(t, root, filepath.Base(path), "x")
		setTimes(t, timesOld.Add(time.Duration(i)*time.Hour), path)
	}
	setTimes(t, timesOld, root)
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := scanWebUpdatedAt(root, info, webTimesMaxEntries); got != timesOld.Add(4*time.Hour).UnixMilli() {
		t.Fatalf("full scan = %d", got)
	}
	// Entries are walked in name order; the scan stops after f0 and f1.
	if got := scanWebUpdatedAt(root, info, 2); got != timesOld.Add(time.Hour).UnixMilli() {
		t.Fatalf("bounded scan = %d, want the newest of the first two entries", got)
	}
}

// Nested changes do not touch the web root's own time: the cached scan is
// reused until something JarPilot does invalidates it.
func TestServiceUpdateTimesCacheInvalidatedByFileChanges(t *testing.T) {
	root := webTree(t)
	c := testConnector(t, testSpec(t, root))
	if st := serviceStatus(t, c, "app"); st.FrontendUpdatedAt != timesOld.UnixMilli() {
		t.Fatalf("initial frontend time = %d", st.FrontendUpdatedAt)
	}
	nested := filepath.Join(root, "assets", "app.js")
	setTimes(t, timesMiddle, nested)
	if st := serviceStatus(t, c, "app"); st.FrontendUpdatedAt != timesOld.UnixMilli() {
		t.Fatalf("unchanged root was scanned again: %d", st.FrontendUpdatedAt)
	}
	sup, _ := c.mgr.Get("app")
	sup.InvalidateFileTimes()
	if st := serviceStatus(t, c, "app"); st.FrontendUpdatedAt != timesMiddle.UnixMilli() {
		t.Fatalf("invalidated cache kept %d", st.FrontendUpdatedAt)
	}

	step := func(label string, change func() error) {
		t.Helper()
		ageTree(t, root)
		sup.InvalidateFileTimes()
		if st := serviceStatus(t, c, "app"); st.FrontendUpdatedAt != timesOld.UnixMilli() {
			t.Fatalf("%s: reset failed: %d", label, st.FrontendUpdatedAt)
		}
		started := time.Now().Add(-2 * time.Second).UnixMilli()
		if err := change(); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		setTimes(t, timesOld, root) // the change is nested; keep the root's own time
		if st := serviceStatus(t, c, "app"); st.FrontendUpdatedAt < started {
			t.Fatalf("%s: frontend time %d not refreshed (want >= %d)", label, st.FrontendUpdatedAt, started)
		}
	}
	step("WriteFile", func() error {
		_, err := c.WriteFile("app", proto.WriteFilePayload{Scope: "web", Path: "assets/app.js", Content: "edited"})
		return err
	})
	step("PutFile", func() error {
		_, err := c.PutFile("app", webTestPut("assets/app.js", ""), webTestUpload([]byte("uploaded")))
		return err
	})
	prepared, err := c.PrepareWebBackup("app", "web:0")
	if err != nil {
		t.Fatal(err)
	}
	backup := prepared["backup"].(*webBackupInfo)
	step("RollbackWebDir", func() error {
		_, err := c.RollbackWebDir("app", proto.WebRollbackPayload{Scope: "web:0", File: backup.File, ExpectedPath: backup.Path})
		return err
	})
	step("DeleteFile", func() error {
		_, err := c.DeleteFile("app", proto.FilePathPayload{Scope: "web", Path: "assets/app.js"})
		return err
	})
}

func TestServiceUpdateTimesSetSpecInvalidates(t *testing.T) {
	first, second := webTree(t), webTree(t)
	setTimes(t, timesMiddle, filepath.Join(second, "index.html"))
	spec := testSpec(t, first)
	c := testConnector(t, spec)
	sup, _ := c.mgr.Get("app")
	if st := sup.Status(); st.FrontendUpdatedAt != timesOld.UnixMilli() {
		t.Fatalf("frontend time = %d", st.FrontendUpdatedAt)
	}
	next := *spec
	next.WebDirs = []string{second}
	sup.SetSpec(&next)
	st := sup.Status()
	if st.FrontendUpdatedAt != timesMiddle.UnixMilli() || len(st.WebUpdatedAt) != 1 || st.WebUpdatedAt[second] == 0 {
		t.Fatalf("new web_dirs not reported: %+v", st.WebUpdatedAt)
	}
	sup.fileTimesMu.Lock()
	_, stale := sup.webTimes[first]
	sup.fileTimesMu.Unlock()
	if stale {
		t.Fatal("removed web dir kept its cache entry")
	}
}

// A request that changes files pushes the new status before its reply, so
// the Server's cached node view is current when the page asks again.
func TestServiceUpdateTimesPushedBeforeReply(t *testing.T) {
	root := webTree(t)
	c := testConnector(t, testSpec(t, root))
	var sent []*proto.Message
	sess := &controlSession{send: func(m *proto.Message) error { sent = append(sent, m); return nil }, close: func() {}}
	payload, _ := json.Marshal(proto.WriteFilePayload{Scope: "web", Path: "assets/app.js", Content: "edited"})
	started := time.Now().Add(-2 * time.Second).UnixMilli()
	c.serveRequest(sess, &proto.Message{Type: proto.TypeReq, ID: "w1", Action: proto.ActionWriteFile, Name: "app", Payload: payload})
	if len(sent) != 2 || sent[0].Type != proto.TypeStatus || sent[1].Type != proto.TypeResp || !sent[1].OK {
		t.Fatalf("messages = %+v", sent)
	}
	var services []Status
	if err := json.Unmarshal(sent[0].Services, &services); err != nil || len(services) != 1 {
		t.Fatalf("pushed services %s: %v", sent[0].Services, err)
	}
	if services[0].FrontendUpdatedAt < started {
		t.Fatalf("pushed frontend time %d is stale", services[0].FrontendUpdatedAt)
	}

	// Reads and failed changes send only the reply.
	sent = nil
	c.serveRequest(sess, &proto.Message{Type: proto.TypeReq, ID: "l1", Action: proto.ActionList})
	bad, _ := json.Marshal(proto.WriteFilePayload{Scope: "web", Path: "../escape.js", Content: "x"})
	c.serveRequest(sess, &proto.Message{Type: proto.TypeReq, ID: "w2", Action: proto.ActionWriteFile, Name: "app", Payload: bad})
	if len(sent) != 2 || sent[0].Type != proto.TypeResp || sent[1].Type != proto.TypeResp || sent[1].OK {
		t.Fatalf("read/failed requests sent %+v", sent)
	}
	if !c.nodeInfo(false).ServiceUpdateTimes {
		t.Fatal("node info does not announce service update times")
	}
}

// Hand-written relative or filesystem-root web_dirs on an ordinary service are
// not scanned; the valid directory beside them is still reported.
func TestServiceUpdateTimesSkipRelativeAndRootWebDirs(t *testing.T) {
	root := webTree(t)
	volumeRoot := filepath.VolumeName(root) + string(filepath.Separator)
	dirs := []string{".", "relative/web", volumeRoot, root}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/", "//")
	}
	c := testConnector(t, testSpec(t, dirs...))
	st := serviceStatus(t, c, "app")
	if len(st.WebUpdatedAt) != 1 || st.WebUpdatedAt[root] != timesOld.UnixMilli() {
		t.Fatalf("web times = %v, want only %s", st.WebUpdatedAt, root)
	}
	if st.FrontendUpdatedAt != timesOld.UnixMilli() || st.BackendUpdatedAt == 0 {
		t.Fatalf("times = backend %d frontend %d", st.BackendUpdatedAt, st.FrontendUpdatedAt)
	}
	sup, _ := c.mgr.Get("app")
	sup.fileTimesMu.Lock()
	cachedDirs := len(sup.webTimes)
	_, cachedRoot := sup.webTimes[root]
	sup.fileTimesMu.Unlock()
	if cachedDirs != 1 || !cachedRoot {
		t.Fatalf("scan cache holds %d entries (root cached=%v), want only the valid directory", cachedDirs, cachedRoot)
	}
}

// A periodic status push that read the services before a change must not
// land after the status the change pushes; otherwise the Server would keep
// the stale snapshot.
func TestServiceUpdateTimesPeriodicPushDoesNotOverwriteChange(t *testing.T) {
	root := webTree(t)
	c := testConnector(t, testSpec(t, root))
	started := time.Now().Add(-2 * time.Second).UnixMilli()

	var mu sync.Mutex
	var sent []*proto.Message
	staleEntered := make(chan struct{})
	respSent := make(chan struct{})
	var delayOnce sync.Once
	send := func(m *proto.Message) error {
		if m.Type == proto.TypeStatus {
			var services []Status
			if err := json.Unmarshal(m.Services, &services); err != nil || len(services) != 1 {
				t.Errorf("status %s: %v", m.Services, err)
			} else if services[0].FrontendUpdatedAt < started {
				// Hold the stale frame between its snapshot and the wire, as a
				// descheduled ticker goroutine would.
				delayOnce.Do(func() {
					close(staleEntered)
					select {
					case <-respSent:
					case <-time.After(300 * time.Millisecond):
					}
				})
			}
		}
		mu.Lock()
		sent = append(sent, m)
		mu.Unlock()
		if m.Type == proto.TypeResp {
			close(respSent)
		}
		return nil
	}
	sess := &controlSession{send: send, close: func() {}}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := c.pushSessionStatus(sess); err != nil {
			t.Error(err)
		}
	}()
	<-staleEntered
	payload, _ := json.Marshal(proto.WriteFilePayload{Scope: "web", Path: "assets/app.js", Content: "edited"})
	go func() {
		defer wg.Done()
		c.serveRequest(sess, &proto.Message{Type: proto.TypeReq, ID: "w1", Action: proto.ActionWriteFile, Name: "app", Payload: payload})
	}()
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	var lastStatus *proto.Message
	respAt := -1
	for i, m := range sent {
		switch m.Type {
		case proto.TypeStatus:
			lastStatus = m
		case proto.TypeResp:
			respAt = i
			if !m.OK {
				t.Fatalf("write failed: %s", m.Error)
			}
		}
	}
	if respAt != len(sent)-1 || len(sent) != 3 {
		t.Fatalf("got %d messages, reply at %d; want stale status, new status, reply", len(sent), respAt)
	}
	var services []Status
	if err := json.Unmarshal(lastStatus.Services, &services); err != nil || len(services) != 1 {
		t.Fatalf("last status %s: %v", lastStatus.Services, err)
	}
	if services[0].FrontendUpdatedAt < started {
		t.Fatalf("last status pushed has stale frontend time %d (want >= %d)", services[0].FrontendUpdatedAt, started)
	}
}
