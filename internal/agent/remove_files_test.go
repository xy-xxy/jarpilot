package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func removeFixture(t *testing.T) (*Connector, string) {
	t.Helper()
	paths := NewPaths(filepath.Join(t.TempDir(), "agent"))
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	base, err := resolveExistingPath(paths.Base)
	if err != nil {
		t.Fatal(err)
	}
	return c, base
}

func writeTree(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, name := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("12345"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mustAdd(t *testing.T, c *Connector, spec *ServiceSpec) {
	t.Helper()
	if err := c.mgr.Add(spec); err != nil {
		t.Fatal(err)
	}
}

func planItems(t *testing.T, c *Connector, name string) (map[string]proto.RemoveItem, string) {
	t.Helper()
	plan, err := c.RemovePlan(name)
	if err != nil {
		t.Fatal(err)
	}
	items := map[string]proto.RemoveItem{}
	for _, item := range plan.Items {
		items[item.ID] = item
	}
	return items, plan.Revision
}

func assertGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if exists(path) {
			t.Errorf("%s still exists", path)
		}
	}
}

func assertKept(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if !exists(path) {
			t.Errorf("%s was deleted", path)
		}
	}
}

func TestRemoveServiceDeletesOnlySelectedFiles(t *testing.T) {
	c, base := removeFixture(t)
	app := filepath.Join(base, "apps", "cache")
	writeTree(t, base, "apps/cache/bin/redis", "apps/cache/redis.conf", "apps/other/keep", "cache/cache/dump.rdb", "cache/other/keep", "backups/cache/a.jar", "logs/cache.log", "logs/cache.log.1", "logs/cache-2.log", "logs/agent.log")
	if err := os.WriteFile(filepath.Join(app, "redis.conf"), []byte("port 1\ndir \""+filepath.ToSlash(filepath.Join(base, "cache", "cache"))+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, c, &ServiceSpec{Name: "cache", Kind: "redis", WorkDir: app, Exec: []string{filepath.Join(app, "bin", "redis"), filepath.Join(app, "redis.conf")}})
	items, revision := planItems(t, c, "cache")
	if len(items) != 4 {
		t.Fatalf("plan = %+v", items)
	}
	for id, files := range map[string]int{"program": 2, "data-cache": 1, "backups": 1, "logs": 2} {
		if item := items[id]; item.Blocked != "" || item.Files != files || item.Bytes == 0 {
			t.Fatalf("%s = %+v", id, item)
		}
	}
	if items["program"].Path != app || items["data-cache"].Path != filepath.Join(base, "cache", "cache") {
		t.Fatalf("plan paths = %+v", items)
	}

	// Nothing may be touched when the request does not match the plan.
	for name, p := range map[string]proto.RemovePayload{
		"stale":     {Items: []string{"program"}, Revision: "x"},
		"unknown":   {Items: []string{"program", "etc"}, Revision: revision},
		"duplicate": {Items: []string{"program", "program"}, Revision: revision},
	} {
		if _, err := c.RemoveService("cache", p); err == nil {
			t.Fatalf("%s request was accepted", name)
		}
		if _, err := c.mgr.Get("cache"); err != nil {
			t.Fatalf("%s request removed the service", name)
		}
		assertKept(t, app)
	}

	out, err := c.RemoveService("cache", proto.RemovePayload{Items: []string{"program", "logs"}, Revision: revision})
	if err != nil {
		t.Fatal(err)
	}
	if removed := out["removed"].([]string); len(removed) != 2 || len(out["failed"].([]map[string]string)) != 0 {
		t.Fatalf("result = %+v", out)
	}
	assertGone(t, app, filepath.Join(base, "logs", "cache.log"), filepath.Join(base, "logs", "cache.log.1"), c.paths.ServiceSpec("cache"))
	assertKept(t, filepath.Join(base, "cache", "cache", "dump.rdb"), filepath.Join(base, "backups", "cache", "a.jar"), filepath.Join(base, "apps", "other", "keep"), filepath.Join(base, "cache", "other", "keep"), filepath.Join(base, "logs", "cache-2.log"), filepath.Join(base, "logs", "agent.log"))
	if leftovers, _ := filepath.Glob(filepath.Join(base, "*", ".tmp-removed-*")); len(leftovers) != 0 {
		t.Fatalf("trash left behind: %v", leftovers)
	}
}

func TestRemoveServiceKeepsFilesByDefault(t *testing.T) {
	c, base := removeFixture(t)
	writeTree(t, base, "apps/app/app.jar", "logs/app.log", "backups/app/old.jar")
	mustAdd(t, c, &ServiceSpec{Name: "app", JarPath: filepath.Join(base, "apps", "app", "app.jar")})
	if _, err := c.RemoveService("app", proto.RemovePayload{}); err != nil {
		t.Fatal(err)
	}
	assertGone(t, c.paths.ServiceSpec("app"))
	assertKept(t, filepath.Join(base, "apps", "app", "app.jar"), filepath.Join(base, "logs", "app.log"), filepath.Join(base, "backups", "app", "old.jar"))
}

func TestRemoveExternalJarDeletesOnlyThatFile(t *testing.T) {
	c, _ := removeFixture(t)
	dir := filepath.Join(t.TempDir(), "srv", "orders")
	writeTree(t, dir, "orders.jar", "application.yml", "web/index.html")
	jar := filepath.Join(dir, "orders.jar")
	mustAdd(t, c, &ServiceSpec{Name: "orders", JarPath: jar, WorkDir: dir, WebDirs: []string{filepath.Join(dir, "web")}})
	mustAdd(t, c, &ServiceSpec{Name: "neighbour", JarPath: filepath.Join(dir, "other.jar"), WorkDir: dir})
	items, revision := planItems(t, c, "orders")
	if items["jar"].Path != jar || items["jar"].Blocked != "" || items["program"].Path != "" || items["web-0"].Blocked != "" {
		t.Fatalf("plan = %+v", items)
	}
	if _, err := c.RemoveService("orders", proto.RemovePayload{Items: []string{"jar", "web-0"}, Revision: revision}); err != nil {
		t.Fatal(err)
	}
	assertGone(t, jar, filepath.Join(dir, "web"))
	assertKept(t, filepath.Join(dir, "application.yml"))
}

func TestRemovePlanBlocksSharedAndForeignFiles(t *testing.T) {
	c, base := removeFixture(t)
	outside := filepath.Join(t.TempDir(), "srv")
	writeTree(t, outside, "shared.jar", "site/index.html", "site/admin/index.html", "proxy/conf/nginx.conf", "data/object", "nacos/target/nacos-server.jar", "nacos/bin/startup.sh")
	writeTree(t, base, "apps/first/first.jar", "apps/first/second.jar", "apps/store/bin/minio")
	if err := os.WriteFile(filepath.Join(outside, "nacos", "bin", "startup.sh"), []byte("MODE=standalone\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.cfg.Nginx = &NginxConfig{Bin: filepath.Join(outside, "proxy", "nginx"), ConfDir: filepath.Join(outside, "proxy", "conf")}
	mustAdd(t, c, &ServiceSpec{Name: "a", JarPath: filepath.Join(outside, "shared.jar")})
	mustAdd(t, c, &ServiceSpec{Name: "b", Exec: []string{"/bin/java", "-jar", filepath.Join(outside, "shared.jar")}})
	mustAdd(t, c, &ServiceSpec{Name: "first", JarPath: filepath.Join(base, "apps", "first", "first.jar")})
	mustAdd(t, c, &ServiceSpec{Name: "second", JarPath: filepath.Join(base, "apps", "first", "second.jar")})
	mustAdd(t, c, &ServiceSpec{Name: "site", FrontendOnly: true, WebDirs: []string{filepath.Join(outside, "site"), filepath.Join(outside, "proxy")}})
	mustAdd(t, c, &ServiceSpec{Name: "admin", FrontendOnly: true, WebDirs: []string{filepath.Join(outside, "site", "admin")}})
	mustAdd(t, c, &ServiceSpec{Name: "shell", Exec: []string{filepath.Join(outside, "site", "index.html")}})
	mustAdd(t, c, &ServiceSpec{Name: "store", Kind: "minio", WorkDir: filepath.Join(base, "apps", "store"), Exec: []string{filepath.Join(base, "apps", "store", "bin", "minio"), "server", filepath.Join(outside, "data")}})
	mustAdd(t, c, &ServiceSpec{Name: "nacos", Kind: "nacos", NacosMajor: 3, JarPath: filepath.Join(outside, "nacos", "target", "nacos-server.jar"), WorkDir: filepath.Join(outside, "nacos")})
	for _, tc := range []struct{ service, id, want string }{
		{"a", "jar", "服务 b 正在使用"},
		{"first", "program", "服务 second 正在使用"},
		{"second", "jar", ""},
		{"site", "web-0", "正在使用其中的文件"},
		{"site", "web-1", "反向代理"},
		{"admin", "web-0", "前端目录内"},
		{"shell", "external", "手工处理"},
		{"store", "program", ""},
		{"store", "custom-data", "手工处理"},
		{"nacos", "external", "手工处理"},
	} {
		items, revision := planItems(t, c, tc.service)
		item, ok := items[tc.id]
		if !ok || tc.want == "" && item.Blocked != "" || tc.want != "" && !strings.Contains(item.Blocked, tc.want) {
			t.Errorf("%s/%s = %+v, want %q", tc.service, tc.id, item, tc.want)
		}
		if tc.want == "" {
			continue
		}
		if _, err := c.RemoveService(tc.service, proto.RemovePayload{Items: []string{tc.id}, Revision: revision}); err == nil {
			t.Errorf("%s/%s was deleted although blocked", tc.service, tc.id)
		}
		if _, err := c.mgr.Get(tc.service); err != nil {
			t.Errorf("%s was removed by a rejected request", tc.service)
		}
	}
	assertKept(t, filepath.Join(outside, "shared.jar"), filepath.Join(outside, "site", "admin", "index.html"), filepath.Join(outside, "data", "object"), filepath.Join(outside, "nacos", "bin", "startup.sh"), filepath.Join(base, "apps", "first", "second.jar"))
}

func TestRemovePlanProtectsTheAgent(t *testing.T) {
	c, base := removeFixture(t)
	writeTree(t, base, "jdk/x/bin/java", "services/keep.yaml.txt")
	mustAdd(t, c, &ServiceSpec{Name: "site", FrontendOnly: true, WebDirs: []string{base, filepath.Dir(base), filepath.Join(base, "jdk"), filepath.Join(base, "apps", "other-service")}})
	writeTree(t, base, "apps/other-service/index.html")
	mustAdd(t, c, &ServiceSpec{Name: "agent", JarPath: filepath.Join(t.TempDir(), "agent.jar")})
	writeTree(t, base, "logs/agent.log")
	if items, _ := planItems(t, c, "agent"); len(items) != 0 {
		t.Errorf("the Agent's own log may be deleted: %+v", items)
	}
	items, _ := planItems(t, c, "site")
	for i := 0; i < 4; i++ {
		if item := items["web-"+string(rune('0'+i))]; !strings.Contains(item.Blocked, "Agent") && !strings.Contains(item.Blocked, "手工处理") {
			t.Errorf("web-%d = %+v", i, item)
		}
	}
}

func TestRemoveNeverFollowsLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	c, base := removeFixture(t)
	outside := filepath.Join(t.TempDir(), "srv", "real")
	writeTree(t, outside, "keep/me", "app.jar")
	writeTree(t, base, "apps/app/app.jar")
	link := func(target, path string) {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(outside, "keep"), filepath.Join(base, "apps", "app", "linked"))
	link(outside, filepath.Join(base, "apps", "whole"))
	link(filepath.Join(outside, "app.jar"), filepath.Join(filepath.Dir(outside), "link.jar"))
	link(filepath.Join(outside, "keep"), filepath.Join(filepath.Dir(outside), "site"))
	mustAdd(t, c, &ServiceSpec{Name: "app", JarPath: filepath.Join(base, "apps", "app", "app.jar")})
	mustAdd(t, c, &ServiceSpec{Name: "whole", JarPath: filepath.Join(base, "apps", "whole", "app.jar")})
	mustAdd(t, c, &ServiceSpec{Name: "linkjar", JarPath: filepath.Join(filepath.Dir(outside), "link.jar"), WebDirs: []string{filepath.Join(filepath.Dir(outside), "site")}})
	if items, _ := planItems(t, c, "whole"); items["program"].Blocked == "" {
		t.Fatalf("a linked program directory may be deleted: %+v", items)
	}
	if items, _ := planItems(t, c, "linkjar"); items["jar"].Blocked == "" || items["web-0"].Blocked == "" {
		t.Fatalf("links may be deleted: %+v", items)
	}
	_, revision := planItems(t, c, "app")
	if _, err := c.RemoveService("app", proto.RemovePayload{Items: []string{"program"}, Revision: revision}); err != nil {
		t.Fatal(err)
	}
	assertGone(t, filepath.Join(base, "apps", "app"))
	assertKept(t, filepath.Join(outside, "keep", "me"), filepath.Join(outside, "app.jar"))
}

func TestSystemDirectory(t *testing.T) {
	for path, want := range map[string]bool{
		"/": true, "/data": true, "/data/site": false, "/opt/site": false, "/srv/www": false,
		"/etc/nginx/html/site": true, "/usr/bin/x/y": true, "/usr/share/nginx": true, "/usr/share/nginx/html": false, "/usr/local/nginx/html": false, "/usr/local/nginx": true,
		"/var/www": true, "/var/www/html": false, "/var/lib/mysql": true, "/var/lib/site/www": false,
		"/home/user": true, "/home/user/site": false, "/root/site": false, "/mnt/disk": true, "/mnt/disk/site": false, "/proc/1/cwd": true,
	} {
		if got := systemDirectory("linux", path); got != want {
			t.Errorf("linux %s = %v", path, got)
		}
	}
	for path, want := range map[string]bool{
		`C:\`: true, `D:\web`: true, `D:\web\dist`: false, `D:/web/dist`: false, `C:\Windows\System32\x`: true, `C:\Program Files\App\web`: true, `C:\ProgramData\App\web`: true, `C:\Users\me`: true, `C:\Users\me\site`: false,
	} {
		if got := systemDirectory("windows", path); got != want {
			t.Errorf("windows %s = %v", path, got)
		}
	}
	if !systemDirectory("darwin", "/private/etc/site") || systemDirectory("darwin", "/private/var/folders/x/site") {
		t.Error("darwin /private is not looked through")
	}
}

// Nacos keeps its embedded database inside the installation, so removing the
// program directory removes data: it must say so and not be preselected.
func TestRemovePlanMarksDataInsideProgramDirectory(t *testing.T) {
	c, base := removeFixture(t)
	for _, name := range []string{"derby", "mysql", "fresh"} {
		home := filepath.Join(base, "apps", name, "nacos")
		writeTree(t, home, "target/nacos-server.jar", "conf/application.properties")
		if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "bin", "startup.sh"), []byte("MODE=standalone\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		mustAdd(t, c, &ServiceSpec{Name: name, Kind: "nacos", NacosMajor: 3, JarPath: filepath.Join(home, "target", "nacos-server.jar"), WorkDir: home})
	}
	writeTree(t, filepath.Join(base, "apps", "derby", "nacos"), "data/derby-data/seg0/c10.dat")
	writeTree(t, filepath.Join(base, "apps", "mysql", "nacos"), "data/protocol/raft/log")
	writeTree(t, base, "apps/plain/app.jar")
	mustAdd(t, c, &ServiceSpec{Name: "plain", JarPath: filepath.Join(base, "apps", "plain", "app.jar")})
	writeTree(t, base, "apps/s3/minio", "apps/s3/objects/bucket")
	mustAdd(t, c, &ServiceSpec{Name: "s3", Kind: "minio", Exec: []string{filepath.Join(base, "apps", "s3", "minio"), "server", filepath.Join(base, "apps", "s3", "objects")}})

	for _, tc := range []struct {
		name, label string
		data        bool
	}{
		{"derby", "Nacos 内置数据库", true},
		{"mysql", "Nacos 的 data 目录", true},
		{"s3", "持久化数据", true},
		{"fresh", "全部内容", false},
		{"plain", "全部内容", false},
	} {
		items, _ := planItems(t, c, tc.name)
		item, ok := items["program"]
		if !ok || item.Blocked != "" || item.Data != tc.data || !strings.Contains(item.Label, tc.label) {
			t.Errorf("%s: program item = %+v", tc.name, item)
		}
	}
}
