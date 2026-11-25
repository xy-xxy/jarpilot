package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/spec"
)

func containerTestConnector(t *testing.T) *Connector {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := os.MkdirAll(paths.ServicesDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.LogsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	c := &Connector{cfg: cfg, paths: paths, mgr: NewManager(cfg, paths)}
	t.Cleanup(c.mgr.StopAll)
	return c
}

func webDeploy(name string, change func(*proto.ContainerDeployPayload)) proto.ContainerDeployPayload {
	p := proto.ContainerDeployPayload{ContainerSource: proto.ContainerSource{Type: "local"}, Start: true,
		Spec: ServiceSpec{Name: name, Container: &ContainerSpec{Image: "web:1"}, Restart: RestartPolicy{Enabled: true, BackoffSeconds: 1}}}
	if change != nil {
		change(&p)
	}
	return p
}

func unusedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
}

func waitServiceState(t *testing.T, c *Connector, name string, want State) Status {
	t.Helper()
	sup, err := c.mgr.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	var status Status
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if status = sup.Status(); status.State == want {
			return status
		}
	}
	t.Fatalf("%s is %s (%s), want %s", name, status.State, status.LastError, want)
	return status
}

func fakeContainerOf(t *testing.T, dir, name string) *fakeContainer {
	t.Helper()
	var found *fakeContainer
	withFakeDocker(dir, func(state *fakeDockerState) { found = state.container(name) })
	return found
}

func TestContainerDeployAndLifecycle(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	port := unusedPort(t)
	out, err := c.ContainerDeploy(webDeploy("shop", func(p *proto.ContainerDeployPayload) {
		p.Spec.Container.Ports = []string{port + ":80"}
		p.Spec.Container.Mounts = []string{"./conf:/etc/shop:ro", "shop-data:/data"}
		p.Spec.Container.Memory, p.Spec.Container.CPUs, p.Spec.Container.Network = "512m", "1.5", "appnet"
		p.Spec.Container.Options = []string{"--shm-size=1g", "--init"}
		p.Spec.Container.Command = []string{"serve", "--verbose"}
		p.Spec.Env = map[string]string{"PASSWORD": "s3cret", "MULTI": "a\nb"}
		p.Spec.AutoStart = true
	}))
	if err != nil || out["started"] != true || out["start_error"] != nil {
		t.Fatalf("deploy: %v, %v", out, err)
	}
	status := waitServiceState(t, c, "shop", StateRunning)
	if status.Kind != "container" || status.Container == nil || status.Container.Image != "web:1" || status.Container.ID == "" || status.UptimeSec < 0 {
		t.Fatalf("status: %+v %+v", status, status.Container)
	}
	made := fakeContainerOf(t, dir, "shop")
	line := strings.Join(made.Args, " ")
	for _, want := range []string{"--restart no", "-p " + port + ":80", "-v " + filepath.Join(c.paths.AppsDir(), "shop", "conf") + ":/etc/shop:ro", "-v shop-data:/data",
		"--memory 512m", "--cpus 1.5", "--network appnet", "--shm-size=1g --init web:1 serve --verbose", "--log-opt max-size=20m", "--stop-timeout 15"} {
		if !strings.Contains(line, want) {
			t.Errorf("create lacks %q: %s", want, line)
		}
	}
	if strings.Contains(line, "s3cret") {
		t.Error("a secret is in the command line")
	}
	if env := strings.Join(made.Env, "|"); !strings.Contains(env, "PASSWORD=s3cret") || !strings.Contains(env, "MULTI=a\nb") {
		t.Errorf("environment: %q", env)
	}
	if left, _ := filepath.Glob(filepath.Join(c.paths.Base, "run", ".container-env-*")); len(left) > 0 {
		t.Errorf("env file left: %v", left)
	}
	if info, err := os.Stat(filepath.Join(c.paths.AppsDir(), "shop", "conf")); err != nil || !info.IsDir() {
		t.Errorf("relative mount: %v", err)
	}
	saved, err := LoadServiceSpec(c.paths.ServiceSpec("shop"))
	if err != nil || saved.Container.ImageID != "sha256:"+fakeID("web1") || saved.Container.Runtime != "docker" {
		t.Fatalf("saved: %+v %v", saved, err)
	}

	// A crash is followed by a restart of the same container.
	withFakeDocker(dir, func(state *fakeDockerState) {
		s := state.container("shop")
		s.Running, s.Exit, s.OOM = false, 137, true
	})
	sup, _ := c.mgr.Get("shop")
	waitFor(t, func() bool { return sup.Status().Restarts == 1 && sup.Status().State == StateRunning }, "restart after a crash")
	if again := fakeContainerOf(t, dir, "shop"); again.ID != made.ID || again.Starts != 2 {
		t.Fatalf("crash made a new container: %+v", again)
	}
	if notes, _ := os.ReadFile(c.paths.ServiceLog("shop")); !strings.Contains(string(notes), "OOM") {
		t.Errorf("reason is not noted: %s", notes)
	}

	if err := sup.Stop(); err != nil {
		t.Fatal(err)
	}
	if status := sup.Status(); status.State != StateStopped || fakeContainerOf(t, dir, "shop").Running {
		t.Fatalf("stopped: %+v", status)
	}
	// The same configuration starts the same container, a changed one makes another.
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	waitServiceState(t, c, "shop", StateRunning)
	if again := fakeContainerOf(t, dir, "shop"); again.ID != made.ID {
		t.Fatal("start made a new container")
	}
	edited := *sup.Spec()
	container := *edited.Container
	container.Ports = []string{"18081:80"}
	container.Image, container.ImageID, container.History = "other:9", "", nil // not for this operation to change
	edited.Container = &container
	if _, err := c.mgr.Upsert(&edited); err != nil {
		t.Fatal(err)
	}
	if current := sup.Spec().Container; current.Image != "web:1" || current.ImageID == "" {
		t.Fatalf("editing changed the image: %+v", current)
	}
	if err := sup.Restart(); err != nil {
		t.Fatal(err)
	}
	waitServiceState(t, c, "shop", StateRunning)
	if again := fakeContainerOf(t, dir, "shop"); again.ID == made.ID || !strings.Contains(strings.Join(again.Args, " "), "18081:80") {
		t.Fatalf("changed configuration not applied: %v", again.Args)
	}
	if fakeContainerOf(t, dir, "shop"+containerOldSuffix) != nil {
		t.Error("previous container left behind")
	}
	lines, err := c.containerLogs(sup, 10)
	if err != nil || strings.Join(lines, "|") != "web 1 ready" {
		t.Fatalf("logs: %q %v", lines, err)
	}
}

func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timeout: %s", what)
}

// A setting Docker refuses must not cost the container that worked.
func TestContainerWrongSettingKeepsTheOldContainer(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	if _, err := c.ContainerDeploy(webDeploy("shop", nil)); err != nil {
		t.Fatal(err)
	}
	first := fakeContainerOf(t, dir, "shop").ID
	sup, _ := c.mgr.Get("shop")
	for _, fault := range []string{"create", "start"} {
		edited := *sup.Spec()
		container := *edited.Container
		container.CPUs = "2"
		if fault == "create" {
			container.CPUs = "99"
		} else {
			withFakeDocker(dir, func(state *fakeDockerState) {
				state.StartFails = "Error response from daemon: driver failed programming external connectivity: Bind for 0.0.0.0:80 failed: port is already allocated"
			})
		}
		edited.Container = &container
		if _, err := c.mgr.Upsert(&edited); err != nil {
			t.Fatal(err)
		}
		if err := sup.Restart(); err != nil {
			t.Fatal(err)
		}
		status := waitServiceState(t, c, "shop", StateBackoff)
		if fault == "start" && !strings.Contains(status.LastError, "端口已被占用") {
			t.Errorf("not explained: %s", status.LastError)
		}
		if err := sup.Stop(); err != nil {
			t.Fatal(err)
		}
		if now := fakeContainerOf(t, dir, "shop"); now == nil || now.ID != first {
			t.Fatalf("%s failure lost the container: %+v", fault, now)
		}
		if fakeContainerOf(t, dir, "shop"+containerOldSuffix) != nil {
			t.Fatalf("%s failure left a renamed container", fault)
		}
	}
}

// Data of an image that declares a directory survives a new container.
func TestContainerKeepsUnnamedVolumes(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	out, err := c.ContainerDeploy(webDeploy("db", func(p *proto.ContainerDeployPayload) { p.Spec.Container.Image = "db:1" }))
	if err != nil {
		t.Fatal(err)
	}
	if warnings := out["warnings"].([]string); len(warnings) != 1 || !strings.Contains(warnings[0], "/var/lib/db") {
		t.Errorf("warnings: %v", warnings)
	}
	volume := fakeContainerOf(t, dir, "db").Mounts[0]["Name"]
	sup, _ := c.mgr.Get("db")
	edited := *sup.Spec()
	container := *edited.Container
	container.Memory = "1g"
	edited.Container = &container
	if _, err := c.mgr.Upsert(&edited); err != nil {
		t.Fatal(err)
	}
	if err := sup.Restart(); err != nil {
		t.Fatal(err)
	}
	waitServiceState(t, c, "db", StateRunning)
	now := fakeContainerOf(t, dir, "db")
	if len(now.Mounts) != 1 || now.Mounts[0]["Name"] != volume || now.Mounts[0]["Destination"] != "/var/lib/db" {
		t.Fatalf("volume %s was not handed on: %v", volume, now.Mounts)
	}
	// Once it is mounted explicitly, the unnamed one is not.
	old := &containerInspect{}
	old.Mounts = append(old.Mounts, struct{ Type, Name, Source, Destination string }{"volume", volume, "", "/var/lib/db"},
		struct{ Type, Name, Source, Destination string }{"volume", "named", "", "/x"})
	sp := *sup.Spec()
	if got := oldVolumes(&sp, old); !reflect.DeepEqual(got, []string{volume + ":/var/lib/db"}) {
		t.Errorf("volumes: %v", got)
	}
	with := *sp.Container
	with.Mounts = []string{"/data/db:/var/lib/db/"}
	sp.Container = &with
	if got := oldVolumes(&sp, old); len(got) != 0 {
		t.Errorf("volumes: %v", got)
	}
}

func TestContainerImageUpdateAndRollback(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	if _, err := c.ContainerDeploy(webDeploy("shop", nil)); err != nil {
		t.Fatal(err)
	}
	first := fakeContainerOf(t, dir, "shop").ID
	local := func(image string) proto.ContainerUpdatePayload {
		return proto.ContainerUpdatePayload{ContainerSource: proto.ContainerSource{Type: "local"}, Image: image}
	}
	// One that does not run: the old container comes back, with its own contents.
	_, err := c.ContainerUpdate("shop", local("bad:1"))
	if err == nil || !strings.Contains(err.Error(), "已恢复原来的容器") || !strings.Contains(err.Error(), "config missing") {
		t.Fatalf("bad image: %v", err)
	}
	waitServiceState(t, c, "shop", StateRunning)
	sup, _ := c.mgr.Get("shop")
	if now := fakeContainerOf(t, dir, "shop"); now.ID != first || !now.Running || sup.Spec().Container.Image != "web:1" || len(sup.Spec().Container.History) != 0 {
		t.Fatalf("not restored: %+v %+v", now, sup.Spec().Container)
	}
	if saved, _ := LoadServiceSpec(c.paths.ServiceSpec("shop")); saved.Container.Image != "web:1" {
		t.Fatalf("saved image: %s", saved.Container.Image)
	}
	if _, err := c.ContainerUpdate("shop", local("web:1")); err == nil || !strings.Contains(err.Error(), "相同") {
		t.Fatalf("same image: %v", err)
	}
	if _, err := c.ContainerUpdate("shop", local("arm:1")); err == nil {
		// Other systems emulate foreign CPUs; there the image simply runs.
		if _, err := c.ContainerUpdate("shop", local("web:1")); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := c.ContainerUpdate("shop", local("web:2")); err != nil || out["started"] != true {
		t.Fatalf("update: %v %v", out, err)
	}
	waitServiceState(t, c, "shop", StateRunning)
	current := sup.Spec().Container
	if current.Image != "web:2" || current.ImageID != "sha256:"+fakeID("web2") || len(current.History) == 0 || current.History[0].Image != "web:1" {
		t.Fatalf("after update: %+v", current)
	}
	if fakeContainerOf(t, dir, "shop").ID == first || fakeContainerOf(t, dir, "shop"+containerOldSuffix) != nil {
		t.Fatal("old container is still there")
	}
	if _, err := c.ContainerUpdate("shop", proto.ContainerUpdatePayload{HistoryID: "sha256:" + fakeID("web1")}); err != nil {
		t.Fatal(err)
	}
	if current := sup.Spec().Container; current.Image != "web:1" || current.History[0].Image != "web:2" {
		t.Fatalf("after going back: %+v", current)
	}
	if _, err := c.ContainerUpdate("shop", proto.ContainerUpdatePayload{HistoryID: "sha256:" + fakeID("nothing")}); err == nil {
		t.Fatal("unknown history accepted")
	}
	// While stopped only the definition changes.
	if err := sup.Stop(); err != nil {
		t.Fatal(err)
	}
	if out, err := c.ContainerUpdate("shop", local("web:2")); err != nil || out["started"] != false || sup.Status().State != StateStopped {
		t.Fatalf("update while stopped: %v %v %s", out, err, sup.Status().State)
	}
	// A moved tag does not change what runs.
	withFakeDocker(dir, func(state *fakeDockerState) {
		state.Images[fakeID("web2")].Tags = nil
		state.Images[fakeID("web3")] = &fakeImage{Tags: []string{"web:2"}, Arch: "amd64", Exit: -1}
	})
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	waitServiceState(t, c, "shop", StateRunning)
	if now := fakeContainerOf(t, dir, "shop"); now.Image != fakeID("web2") {
		t.Fatal("a moved tag changed the image")
	}
}

// A new health check of the image decides about an update.
func TestContainerImageHealth(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	withFakeDocker(dir, func(state *fakeDockerState) {
		state.Images[fakeID("web1")].Health = "healthy"
		state.Images[fakeID("web2")].Health = "unhealthy"
	})
	if _, err := c.ContainerDeploy(webDeploy("shop", nil)); err != nil {
		t.Fatal(err)
	}
	sup, _ := c.mgr.Get("shop")
	waitFor(t, func() bool { s := sup.Status(); return s.Healthy != nil && *s.Healthy }, "healthy")
	if _, err := c.ContainerUpdate("shop", proto.ContainerUpdatePayload{ContainerSource: proto.ContainerSource{Type: "local"}, Image: "web:2"}); err == nil || !strings.Contains(err.Error(), "健康检查") {
		t.Fatalf("unhealthy image: %v", err)
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.Images[fakeID("web1")].Health = "unhealthy" })
	waitFor(t, func() bool { s := sup.Status(); return s.Healthy != nil && !*s.Healthy }, "unhealthy")
}

// The container belongs to Docker: it goes on without the Agent, and the next
// one finds it.
func TestContainerSurvivesTheAgent(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	if _, err := c.ContainerDeploy(webDeploy("shop", nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ContainerDeploy(webDeploy("idle", func(p *proto.ContainerDeployPayload) { p.Start = false })); err != nil {
		t.Fatal(err)
	}
	id := fakeContainerOf(t, dir, "shop").ID
	c.mgr.StopAll()
	if now := fakeContainerOf(t, dir, "shop"); !now.Running {
		t.Fatal("stopping the Agent stopped the container")
	}
	next := &Connector{cfg: c.cfg, paths: c.paths, mgr: NewManager(c.cfg, c.paths)}
	t.Cleanup(next.mgr.StopAll)
	if err := next.mgr.LoadAll(); err != nil {
		t.Fatal(err)
	}
	if err := next.mgr.RecoverProcesses(); err != nil {
		t.Fatal(err)
	}
	next.mgr.reconcileContainers()
	waitServiceState(t, next, "shop", StateRunning)
	waitServiceState(t, next, "idle", StateStopped)
	sup, _ := next.mgr.Get("shop")
	if now := fakeContainerOf(t, dir, "shop"); now.ID != id || now.Starts != 1 || sup.Status().Restarts != 0 {
		t.Fatalf("container was restarted: %+v", now)
	}
	// Supervised again, with stopping by hand told apart from a stop here.
	if err := sup.Stop(); err != nil {
		t.Fatal(err)
	}
	next.mgr.reconcileContainers()
	if sup.Status().State != StateStopped {
		t.Fatal("a stopped service was taken up again")
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.container("shop").Running = true })
	next.mgr.reconcileContainers()
	waitServiceState(t, next, "shop", StateRunning)
}

// An upgrade leaves containers alone, does not start stopped ones, and leaves
// nothing that an Agent without container support would refuse.
func TestContainerUpgradeHandoff(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	for _, name := range []string{"running", "stopped"} {
		if _, err := c.ContainerDeploy(webDeploy(name, func(p *proto.ContainerDeployPayload) { p.Spec.AutoStart = true })); err != nil {
			t.Fatal(err)
		}
	}
	stopped, _ := c.mgr.Get("stopped")
	if err := stopped.Stop(); err != nil {
		t.Fatal(err)
	}
	c.mgr.dailyFired["running"] = time.Now().Format("2006-01-02 15:04")
	id := fakeContainerOf(t, dir, "running").ID
	if err := c.mgr.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(handoffManifestPath(c.paths))
	if err != nil {
		t.Fatal(err)
	}
	var manifest handoffManifest
	if err := json.Unmarshal(data, &manifest); err != nil || len(manifest.Services) != 0 || len(manifest.DailyFired) != 0 {
		t.Fatalf("manifest names containers: %s", data)
	}
	// Given up: supervision goes on.
	if err := c.mgr.AbortUpgrade(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(containerHandoffPath(c.paths)); !os.IsNotExist(err) {
		t.Fatal("handoff file left after an abort")
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.container("running").Running = false })
	running, _ := c.mgr.Get("running")
	waitFor(t, func() bool { return running.Status().Restarts == 1 && running.Status().State == StateRunning }, "supervision after an abort")

	if err := c.mgr.PrepareUpgrade(); err != nil {
		t.Fatal(err)
	}
	next := &Connector{cfg: c.cfg, paths: c.paths, mgr: NewManager(c.cfg, c.paths)}
	t.Cleanup(next.mgr.StopAll)
	if err := next.mgr.LoadAll(); err != nil {
		t.Fatal(err)
	}
	if err := next.mgr.RecoverProcesses(); err != nil {
		t.Fatal(err)
	}
	if next.mgr.dailyFired["running"] == "" {
		t.Error("daily restart would run twice")
	}
	next.mgr.StartAutoStart()
	waitServiceState(t, next, "running", StateRunning)
	waitServiceState(t, next, "stopped", StateStopped)
	if now := fakeContainerOf(t, dir, "running"); now.ID != id || now.Starts != 2 {
		t.Fatalf("upgrade restarted the container: %+v", now)
	}
	for _, path := range []string{handoffManifestPath(c.paths), containerHandoffPath(c.paths)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s left behind", path)
		}
	}
}

func TestContainerRefusals(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	withFakeDocker(dir, func(state *fakeDockerState) {
		state.Containers[fakeID("foreign")] = &fakeContainer{ID: fakeID("foreign"), Name: "foreign", Image: fakeID("web1"), Running: true}
	})
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	for want, change := range map[string]func(*proto.ContainerDeployPayload){
		"同名容器":   func(p *proto.ContainerDeployPayload) { p.Spec.Name = "foreign" },
		"没有这个镜像": func(p *proto.ContainerDeployPayload) { p.Spec.Container.Image = "nothing:1" },
		"已被占用": func(p *proto.ContainerDeployPayload) {
			p.Spec.Container.Ports = []string{fmt.Sprintf("127.0.0.1:%d:80", port)}
		},
		"端口映射":       func(p *proto.ContainerDeployPayload) { p.Spec.Container.Ports = []string{"80"} },
		"未知的镜像来源":    func(p *proto.ContainerDeployPayload) { p.Type = "elsewhere" },
		"镜像名":        func(p *proto.ContainerDeployPayload) { p.Spec.Container.Image = "--privileged" },
		"没有镜像包":      func(p *proto.ContainerDeployPayload) { p.Type, p.Path = "path", "relative.tar" },
		"至少 2 个字符":   func(p *proto.ContainerDeployPayload) { p.Spec.Name = "x" },
		"不能配置 JAR":   func(p *proto.ContainerDeployPayload) { p.Spec.Exec = []string{"/bin/sh"} },
		"标签或":        func(p *proto.ContainerDeployPayload) { p.Type, p.Spec.Container.Image = "pull", "hub.local/missing:1" },
		"由 JarPilot": func(p *proto.ContainerDeployPayload) { p.Spec.Container.Options = []string{"--rm"} },
	} {
		out, err := c.ContainerDeploy(webDeploy("shop", change))
		if want == "标签或" {
			want = "仓库中没有"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v %v", want, out, err)
		}
	}
	if list := c.mgr.List(); len(list) != 0 {
		t.Fatalf("registered: %+v", list)
	}
	// A file that is meant to be mounted must be there; Docker would make a directory.
	if out, err := c.ContainerDeploy(webDeploy("conf", func(p *proto.ContainerDeployPayload) {
		p.Spec.Container.Mounts = []string{"./app.conf:/etc/app.conf:ro"}
		p.Spec.Restart.Enabled = false
	})); err != nil || !strings.Contains(fmt.Sprint(out["start_error"]), "上传到服务目录") {
		t.Fatalf("missing file: %v %v", out, err)
	}
	// Links do not lead out of the service directory.
	if err := os.Symlink(t.TempDir(), filepath.Join(c.paths.AppsDir(), "conf", "out")); err == nil {
		sp := &ServiceSpec{Name: "conf", WorkDir: filepath.Join(c.paths.AppsDir(), "conf"), Container: &ContainerSpec{Mounts: []string{"./out/x:/x"}}}
		if err := prepareMounts(sp); err == nil || !strings.Contains(err.Error(), "服务目录之外") {
			t.Errorf("link: %v", err)
		}
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.Down = true })
	if _, err := c.ContainerDeploy(webDeploy("late", nil)); !errors.Is(err, errContainerUnavailable) || !strings.Contains(err.Error(), "Docker 没有运行") {
		t.Errorf("daemon down: %v", err)
	}
	if info, err := c.ContainerInfo(proto.ContainerInfoPayload{}); err != nil || info.Available || !strings.Contains(info.Reason, "Docker 没有运行") {
		t.Errorf("info: %+v %v", info, err)
	}
	containerLookPath = func(string) (string, error) { return "", os.ErrNotExist }
	if info, err := c.ContainerInfo(proto.ContainerInfoPayload{}); err != nil || info.Available || !strings.Contains(info.Reason, "没有安装") {
		t.Errorf("info: %+v %v", info, err)
	}
	// Not through the general service operations.
	if _, err := handleAdd(c, &proto.Message{Payload: json.RawMessage(`{"name":"sneaky","kind":"container","container":{"image":"web:1"}}`)}, nil); err == nil {
		t.Error("added without deployment")
	}
	if _, err := c.mgr.Upsert(&ServiceSpec{Name: "sneaky", Kind: "container", Container: &ContainerSpec{Image: "web:1"}}); err == nil {
		t.Error("upserted without deployment")
	}
}

// After a boot the Agent may be up before Docker.
func TestContainerWaitsForDocker(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	if _, err := c.ContainerDeploy(webDeploy("shop", func(p *proto.ContainerDeployPayload) {
		p.Start = false
		p.Spec.Restart = RestartPolicy{Enabled: true, MaxRetries: 1, BackoffSeconds: 1}
	})); err != nil {
		t.Fatal(err)
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.Down = true })
	sup, _ := c.mgr.Get("shop")
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return sup.Status().Restarts >= 2 }, "retries")
	if status := sup.Status(); status.State == StateFailed || !strings.Contains(status.LastError, "Docker 没有运行") {
		t.Fatalf("given up: %+v", status)
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.Down = false })
	waitServiceState(t, c, "shop", StateRunning)
}

// A restart of Docker is waited for; the container is not given up at once.
func TestContainerDaemonRestart(t *testing.T) {
	dir := useFakeDocker(t)
	containerDaemonWait = 5 * time.Second
	c := containerTestConnector(t)
	if _, err := c.ContainerDeploy(webDeploy("shop", nil)); err != nil {
		t.Fatal(err)
	}
	sup, _ := c.mgr.Get("shop")
	withFakeDocker(dir, func(state *fakeDockerState) { state.Down = true })
	time.Sleep(300 * time.Millisecond)
	if status := sup.Status(); status.State != StateRunning {
		t.Fatalf("given up: %+v", status)
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.Down = false; state.container("shop").Running = false })
	waitFor(t, func() bool { return sup.Status().Restarts == 1 && sup.Status().State == StateRunning }, "restart with Docker")
	// Stopping that fails is reported, and the container taken up again later.
	withFakeDocker(dir, func(state *fakeDockerState) { state.StopFails = true })
	if err := sup.Stop(); err == nil || !strings.Contains(err.Error(), "停止容器失败") {
		t.Fatalf("failed stop: %v", err)
	}
	if status := sup.Status(); status.State != StateFailed {
		t.Fatalf("after a failed stop: %+v", status)
	}
	withFakeDocker(dir, func(state *fakeDockerState) { state.StopFails = false })
	c.mgr.reconcileContainers()
	waitServiceState(t, c, "shop", StateRunning)
	if err := sup.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestContainerRemove(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	outside := t.TempDir()
	deploy := func(name string, replace bool) error {
		_, err := c.ContainerDeploy(webDeploy(name, func(p *proto.ContainerDeployPayload) {
			p.Spec.Container.Mounts = []string{"./data:/data", "shop-vol:/vol", outside + ":/outside"}
			p.Replace = replace
		}))
		return err
	}
	if err := deploy("shop", false); err != nil {
		t.Fatal(err)
	}
	// Removing only the service keeps the container, and a new one of that name
	// has to be confirmed.
	if _, err := c.RemoveService("shop", proto.RemovePayload{}); err != nil {
		t.Fatal(err)
	}
	if left := fakeContainerOf(t, dir, "shop"); left == nil || left.Running {
		t.Fatalf("left: %+v", left)
	}
	info, err := c.ContainerInfo(proto.ContainerInfoPayload{})
	if err != nil || len(info.Containers) != 1 || !info.Containers[0].Orphan || len(info.Images) != 5 || !reflect.DeepEqual(info.Networks, []string{"appnet", "host", "none"}) {
		t.Fatalf("info: %+v %v", info, err)
	}
	if err := deploy("shop", false); err == nil || !strings.Contains(err.Error(), "删除同名旧容器") {
		t.Fatalf("same name: %v", err)
	}
	if err := deploy("shop", true); err != nil {
		t.Fatal(err)
	}
	plan, err := c.RemovePlan("shop")
	if err != nil {
		t.Fatal(err)
	}
	items := map[string]proto.RemoveItem{}
	for _, item := range plan.Items {
		items[item.ID] = item
	}
	if items["container"].Path == "" || !items["program"].Data || !items["volume-1"].Data || items["mount-2"].Blocked == "" || items["image-0"].Path == "" {
		t.Fatalf("plan: %+v", plan.Items)
	}
	out, err := c.RemoveService("shop", proto.RemovePayload{Items: []string{"image-0", "volume-1", "container", "program"}, Revision: plan.Revision})
	if err != nil || len(out["failed"].([]map[string]string)) != 0 {
		t.Fatalf("remove: %v %v", out, err)
	}
	withFakeDocker(dir, func(state *fakeDockerState) {
		if len(state.Containers) != 0 || state.Volumes["shop-vol"] || state.image("web:1") != "" {
			t.Errorf("left: %+v %+v", state.Containers, state.Volumes)
		}
	})
	if _, err := os.Stat(filepath.Join(c.paths.AppsDir(), "shop")); !os.IsNotExist(err) {
		t.Error("service directory left")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("foreign directory removed")
	}
}

func TestContainerImageSources(t *testing.T) {
	dir := useFakeDocker(t)
	c := containerTestConnector(t)
	archive := func(content string) string {
		path := filepath.Join(t.TempDir(), "image.tar")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	rt, err := findContainerRuntime("")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ content, want, ref, fault string }{
		{"IMAGES app:3", "", "app:3", ""},
		{"IMAGES app:latest", "app", "app:latest", ""},
		{"IMAGES app:3 side:1", "side:1", "side:1", ""},
		{"IMAGES app:3 side:1", "", "", "多个镜像"},
		{"IMAGES app:3", "other:1", "", "没有 other:1"},
		{"IMAGES @raw", "named:1", "named:1", ""},
		{"IMAGES @raw2", "", "sha256:" + fakeID("@raw2"), ""},
		{"garbage", "", "", "不是 tar 镜像包"},
		{"PK\x03\x04zip", "", "", "zip 文件"},
		{"\x1f\x8bbroken", "", "", "损坏"},
	} {
		ref, err := rt.load(archive(test.content), test.want)
		if ref != test.ref || (err == nil) != (test.fault == "") || err != nil && !strings.Contains(err.Error(), test.fault) {
			t.Errorf("%q wanting %q: %q %v", test.content, test.want, ref, err)
		}
	}
	if _, err := c.ContainerDeploy(webDeploy("app", func(p *proto.ContainerDeployPayload) {
		p.Type, p.Path, p.Spec.Container.Image = "path", archive("IMAGES app:9"), ""
	})); err != nil {
		t.Fatal(err)
	}
	if sup, _ := c.mgr.Get("app"); sup.Spec().Container.Image != "app:9" {
		t.Fatalf("image of the archive: %+v", sup.Spec().Container)
	}
	if _, err := c.ContainerDeploy(webDeploy("pulled", func(p *proto.ContainerDeployPayload) {
		p.Type, p.Username, p.Password, p.Spec.Container.Image = "pull", "robot", "registry-pass", "harbor.local:8443/app/web:5"
	})); err != nil {
		t.Fatal(err)
	}
	withFakeDocker(dir, func(state *fakeDockerState) {
		if state.Login != "registry-pass @ harbor.local:8443" {
			t.Errorf("login: %q", state.Login)
		}
		for _, call := range state.Calls {
			if strings.Contains(strings.Join(call, " "), "registry-pass") {
				t.Errorf("password in %v", call)
			}
		}
	})
	if saved, _ := os.ReadFile(c.paths.ServiceSpec("pulled")); strings.Contains(string(saved), "registry-pass") || strings.Contains(string(saved), "robot") {
		t.Error("registry credentials were saved")
	}
	for ref, want := range map[string]string{"nginx": "", "library/nginx:1": "", "harbor.local/a/b": "harbor.local", "localhost/x": "localhost", "host:5000/x:1": "host:5000"} {
		if got := imageRegistry(ref); got != want {
			t.Errorf("registry of %s: %q", ref, got)
		}
	}
}

func TestContainerHistoryIsLimited(t *testing.T) {
	c := &ContainerSpec{Image: "web:0", ImageID: "sha256:" + fakeID("0")}
	for i := 1; i < 12; i++ {
		id := "sha256:" + fakeID(fmt.Sprint(i))
		c.History = containerHistory(c, id)
		c.Image, c.ImageID = fmt.Sprintf("web:%d", i), id
	}
	if len(c.History) != spec.ContainerHistoryMax || c.History[0].Image != "web:10" {
		t.Fatalf("history: %+v", c.History)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
