package agent

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestNginxResolvedDefaults(t *testing.T) {
	n := &NginxConfig{Bin: filepath.Join("d", "nginx", "nginx.exe")}
	r := n.Resolved()
	if r.Type != "nginx" {
		t.Errorf("type = %q", r.Type)
	}
	if r.Prefix != filepath.Join("d", "nginx") {
		t.Errorf("prefix = %q", r.Prefix)
	}
	if r.ConfDir != filepath.Join("d", "nginx", "conf") {
		t.Errorf("conf_dir = %q", r.ConfDir)
	}
}

func TestNginxResolvedKeepsSystemPrefixForDiscoveredConfig(t *testing.T) {
	bin := filepath.Join("usr", "sbin", "nginx")
	conf := filepath.Join("etc", "nginx", "custom.conf")
	r := (&NginxConfig{Bin: bin, ConfFile: conf}).Resolved()
	if r.Prefix != "" || r.ConfDir != filepath.Dir(conf) {
		t.Fatalf("discovered custom config changed prefix: %+v", r)
	}
	if runtime.GOOS == "linux" {
		r = (&NginxConfig{Bin: "/usr/sbin/nginx", ConfDir: "/etc/nginx"}).Resolved()
		if r.Prefix != "" {
			t.Fatalf("system nginx was forced to binary directory: %+v", r)
		}
	}
}

func TestCrestResolvedDefaults(t *testing.T) {
	n := &NginxConfig{Type: "crest", Bin: filepath.Join("d", "crest", "crest.exe")}
	r := n.Resolved()
	if r.ConfFile != filepath.Join("d", "crest", "crest.yml") {
		t.Errorf("conf_file = %q", r.ConfFile)
	}
	if r.ConfDir != filepath.Join("d", "crest") {
		t.Errorf("conf_dir = %q（应取配置文件所在目录）", r.ConfDir)
	}
}

func TestServiceSpecValidate(t *testing.T) {
	abs := "/a/b.jar"
	if runtime.GOOS == "windows" {
		abs = `C:\a\b.jar`
	}
	ok := &ServiceSpec{Name: "svc-1", JarPath: abs}
	if err := ok.Validate(); err != nil {
		t.Errorf("合法 spec 校验失败: %v", err)
	}
	bad := []*ServiceSpec{
		{Name: "", JarPath: abs},
		{Name: "a b", JarPath: abs},
		{Name: "../x", JarPath: abs},
		{Name: "svc", JarPath: "relative.jar"},
		{Name: "svc"},
	}
	for i, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("case %d 应校验失败: %+v", i, s)
		}
	}
}

func TestDailyRestartValidate(t *testing.T) {
	abs := "/a/b.jar"
	if runtime.GOOS == "windows" {
		abs = `C:\a\b.jar`
	}
	ok := &ServiceSpec{Name: "s", JarPath: abs, DailyRestart: "03:30"}
	if err := ok.Validate(); err != nil {
		t.Errorf("合法 daily_restart 被拒: %v", err)
	}
	for _, bad := range []string{"3:30", "24:00", "aa:bb", "0330"} {
		s := &ServiceSpec{Name: "s", JarPath: abs, DailyRestart: bad}
		if err := s.Validate(); err == nil {
			t.Errorf("非法 daily_restart %q 应被拒", bad)
		}
	}
}
