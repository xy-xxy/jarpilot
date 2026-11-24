package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func nacosHome(t *testing.T, properties string) string {
	t.Helper()
	home := t.TempDir()
	for name, data := range map[string]string{
		"bin/startup.sh":              "#!/bin/bash\n# export MODE=\"cluster\"\nexport MODE=\"cluster\"\nwhile getopts ':m:' opt; do\n  case $opt in m) MODE=$OPTARG;; esac\ndone\nif [ \"${MODE}\" = \"standalone\" ]; then echo cluster; fi\n",
		"bin/startup.cmd":             "@echo off\r\nrem set MODE=\"cluster\"\r\nset MODE=\"cluster\"\r\nif %MODE% == \"cluster\" echo x\r\n",
		"conf/application.properties": properties,
	} {
		path := filepath.Join(home, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func readString(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestNacosModeIsWrittenToTheStartupScripts(t *testing.T) {
	home := nacosHome(t, "server.port=8848\n")
	sh, cmd := readString(t, home, "bin", "startup.sh"), readString(t, home, "bin", "startup.cmd")
	for _, mode := range []string{"standalone", "cluster", "standalone"} {
		if err := configureNacosMode(home, proto.NacosInstallPayload{Major: 3, Mode: mode}); err != nil {
			t.Fatal(err)
		}
		if got, err := nacosDefaultMode(&ServiceSpec{Kind: "nacos", WorkDir: home}); err != nil || got != mode {
			t.Fatalf("mode = %q, %v", got, err)
		}
	}
	if got := readString(t, home, "bin", "startup.sh"); got != strings.Replace(sh, "\nexport MODE=\"cluster\"", "\nexport MODE=\"standalone\"", 1) {
		t.Fatalf("startup.sh changed beyond its default:\n%s", got)
	}
	if got := readString(t, home, "bin", "startup.cmd"); got != strings.Replace(cmd, "\r\nset MODE=\"cluster\"", "\r\nset MODE=\"standalone\"", 1) {
		t.Fatalf("startup.cmd changed beyond its default:\n%q", got)
	}
	// No choice keeps whatever the package ships with.
	untouched := nacosHome(t, "server.port=8848\n")
	if err := configureNacosMode(untouched, proto.NacosInstallPayload{Major: 3}); err != nil || readString(t, untouched, "bin", "startup.sh") != sh {
		t.Fatalf("default mode was changed: %v", err)
	}
}

func TestNacosDatasourceAndMembers(t *testing.T) {
	home := nacosHome(t, "#db.num=1\ndb.num=2\n# db.password=nacos\nserver.port=8848")
	p := proto.NacosInstallPayload{Major: 2, Mode: "cluster", Start: true, DB: &proto.NacosDatabase{Type: "mysql", Host: "10.0.0.5", Port: 3306, Name: "nacos", User: "nacos", Password: `p\w密,#=1`}, Members: []string{"10.0.0.1:8848", "10.0.0.2:8848?raft_port=8807", "nacos-3"}}
	if err := validateNacosMode(p); err != nil {
		t.Fatal(err)
	}
	if err := configureNacosMode(home, p); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "conf", "application.properties")
	text := readString(t, path)
	for _, want := range []string{"#db.num=1\ndb.num=1\n", "# db.password=nacos\n", "server.port=8848\n", "db.url.0=jdbc:mysql://10.0.0.5:3306/nacos?", "db.user.0=nacos\n", `db.password.0=p\\w\u5bc6,#=1` + "\n", "spring.sql.init.platform=mysql\n", "spring.datasource.platform=mysql\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("properties miss %q:\n%s", want, text)
		}
	}
	if info, err := os.Stat(path); err != nil || installOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("credentials are readable by others: %v %v", info.Mode(), err)
	}
	if got := readString(t, home, "conf", "cluster.conf"); got != "10.0.0.1:8848\n10.0.0.2:8848?raft_port=8807\nnacos-3\n" {
		t.Fatalf("cluster.conf = %q", got)
	}
}

func TestNacosClusterNeedsDatabaseAndMembersToStart(t *testing.T) {
	members := []string{"10.0.0.1:8848"}
	for name, tc := range map[string]struct {
		properties string
		p          proto.NacosInstallPayload
		want       string
	}{
		"no database":        {"#db.num=1\n", proto.NacosInstallPayload{Members: members, Start: true}, "外部数据库"},
		"no members":         {"db.num=1\n", proto.NacosInstallPayload{Start: true}, "cluster.conf"},
		"packaged database":  {"db.num=1\n", proto.NacosInstallPayload{Members: members, Start: true}, ""},
		"configured later":   {"#db.num=1\n", proto.NacosInstallPayload{}, ""},
		"standalone needs 0": {"#db.num=1\n", proto.NacosInstallPayload{Mode: "standalone", Start: true}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.p.Mode == "" {
				tc.p.Mode = "cluster"
			}
			err := configureNacosMode(nacosHome(t, tc.properties), tc.p)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNacosModeValidation(t *testing.T) {
	db := proto.NacosInstallPayload{Mode: "standalone", DB: &proto.NacosDatabase{Type: "mysql", Host: "db", Port: 3306, Name: "nacos", User: "u"}}
	with := func(change func(*proto.NacosInstallPayload)) proto.NacosInstallPayload {
		p, copied := db, *db.DB
		p.DB = &copied
		change(&p)
		return p
	}
	for name, p := range map[string]proto.NacosInstallPayload{
		"mode":                with(func(p *proto.NacosInstallPayload) { p.Mode = "cluster -Dx" }),
		"database needs mode": with(func(p *proto.NacosInstallPayload) { p.Mode = "" }),
		"host":                with(func(p *proto.NacosInstallPayload) { p.DB.Host = "db/evil?x=" }),
		"port":                with(func(p *proto.NacosInstallPayload) { p.DB.Port = 0 }),
		"name":                with(func(p *proto.NacosInstallPayload) { p.DB.Name = "a?b" }),
		"user":                with(func(p *proto.NacosInstallPayload) { p.DB.User = "" }),
		"line break":          with(func(p *proto.NacosInstallPayload) { p.DB.Password = "a\nserver.port=1" }),
		"placeholder":         with(func(p *proto.NacosInstallPayload) { p.DB.Password = "${HOME}" }),
		"outer space":         with(func(p *proto.NacosInstallPayload) { p.DB.Password = "a " }),
		"standalone members":  with(func(p *proto.NacosInstallPayload) { p.Members = []string{"10.0.0.1:8848"} }),
		"member":              with(func(p *proto.NacosInstallPayload) { p.Mode, p.Members = "cluster", []string{"10.0.0.1:8848;rm"} }),
	} {
		if err := validateNacosMode(p); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, p := range []proto.NacosInstallPayload{{}, db, with(func(p *proto.NacosInstallPayload) { p.DB.Host = "fe80::1" })} {
		if err := validateNacosMode(p); err != nil {
			t.Errorf("%+v: %v", p, err)
		}
	}
}
