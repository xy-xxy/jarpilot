package agent

import (
	"os"
	"path/filepath"
	"testing"

	"jarpilot/internal/proto"
)

func testConnector(t *testing.T, spec *ServiceSpec) *Connector {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	mgr := NewManager(cfg, paths)
	if spec != nil {
		if err := mgr.Add(spec); err != nil {
			t.Fatal(err)
		}
	}
	c, err := NewConnector(&AgentConfig{ServerURL: "ws://127.0.0.1:1"}, mgr, paths)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func testSpec(t *testing.T, webDirs ...string) *ServiceSpec {
	jarDir := t.TempDir()
	jar := filepath.Join(jarDir, "app.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &ServiceSpec{Name: "app", JarPath: jar, WebDirs: webDirs}
}

func TestScopeDirResolution(t *testing.T) {
	web := t.TempDir()
	spec := testSpec(t, web)
	c := testConnector(t, spec)
	sup, _ := c.mgr.Get("app")

	if d, err := c.serviceScopeDir(sup, ""); err != nil || d != filepath.Dir(spec.JarPath) {
		t.Errorf("jar scope: %v %v", d, err)
	}
	if d, err := c.serviceScopeDir(sup, "web:0"); err != nil || d != web {
		t.Errorf("web:0 scope: %v %v", d, err)
	}
	if _, err := c.serviceScopeDir(sup, "web:5"); err == nil {
		t.Error("越界前端目录序号应报错")
	}
	if _, err := c.serviceScopeDir(sup, "bogus"); err == nil {
		t.Error("未知 scope 应报错")
	}
}

func TestResolveFilePathSafety(t *testing.T) {
	spec := testSpec(t, t.TempDir())
	c := testConnector(t, spec)
	sup, _ := c.mgr.Get("app")

	if _, err := c.resolveFilePath(sup, "../evil", ""); err == nil {
		t.Error("路径穿越应被拒绝")
	}
	if _, err := c.resolveFilePath(sup, "/abs/path", "web:0"); err == nil {
		t.Error("web scope 下绝对路径应被拒绝")
	}
	got, err := c.resolveFilePath(sup, "conf/app.yml", "web:0")
	if err != nil || got != filepath.Join(spec.WebDirs[0], "conf", "app.yml") {
		t.Errorf("web 相对路径解析错误: %v %v", got, err)
	}
}

func TestDeleteFileJarProtection(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	if _, err := c.DeleteFile("app", proto.FilePathPayload{Path: "app.jar"}); err == nil {
		t.Error("删除服务正在使用的 jar 应被拒绝")
	}
	other := filepath.Join(filepath.Dir(spec.JarPath), "x.txt")
	_ = os.WriteFile(other, []byte("x"), 0o644)
	if _, err := c.DeleteFile("app", proto.FilePathPayload{Path: "x.txt"}); err != nil {
		t.Errorf("删除普通文件失败: %v", err)
	}
}

func TestRenameWebDir(t *testing.T) {
	web := t.TempDir()
	spec := testSpec(t, web)
	c := testConnector(t, spec)
	out, err := c.RenameWebDir("app", proto.RenameDirPayload{Scope: "web:0", NewName: "dist_bak"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out["to"].(string)); err != nil {
		t.Errorf("重命名后目录不存在: %v", err)
	}
	if _, err := c.RenameWebDir("app", proto.RenameDirPayload{Scope: "web:0", NewName: "../evil"}); err == nil {
		t.Error("非法目录名应被拒绝")
	}
}

func TestJdkDeleteInUse(t *testing.T) {
	spec := testSpec(t)
	c := testConnector(t, spec)
	jdk := filepath.Join(c.paths.JDKDir(), "jdk8")
	if err := os.MkdirAll(jdk, 0o755); err != nil {
		t.Fatal(err)
	}
	sup, _ := c.mgr.Get("app")
	s := *sup.Spec()
	s.JavaHome = jdk
	if _, err := c.mgr.Upsert(&s); err != nil {
		t.Fatal(err)
	}
	if _, err := c.JdkDelete(proto.JdkNamePayload{Name: "jdk8"}); err == nil {
		t.Error("被服务引用的 JDK 删除应被拒绝")
	}
	s.JavaHome = ""
	if _, err := c.mgr.Upsert(&s); err != nil {
		t.Fatal(err)
	}
	if _, err := c.JdkDelete(proto.JdkNamePayload{Name: "jdk8"}); err != nil {
		t.Errorf("解除引用后删除失败: %v", err)
	}
}
