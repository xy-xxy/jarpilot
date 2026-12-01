package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// The configure arguments of the official Windows build (nginx -V).
const nginxWindowsVersion = `nginx version: nginx/1.26.2
built by cl 16.00.30319.01 (VS 2010)
built with OpenSSL 3.0.14 4 Jun 2024
TLS SNI support enabled
configure arguments: --with-cc=cl --builddir=objs.msvc8 --with-debug --prefix= --conf-path=conf/nginx.conf --pid-path=logs/nginx.pid --http-log-path=logs/access.log --error-log-path=logs/error.log --sbin-path=nginx.exe --http-client-body-temp-path=temp/client_body_temp --http-proxy-temp-path=temp/proxy_temp --http-fastcgi-temp-path=temp/fastcgi_temp --http-scgi-temp-path=temp/scgi_temp --http-uwsgi-temp-path=temp/uwsgi_temp --with-cc-opt=-DFD_SETSIZE=1024 --with-pcre=objs.msvc8/lib/pcre2-10.39 --with-http_ssl_module
`

func TestNginxRuntimeDirsFromBuildOptions(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "nginx")
	cases := map[string]struct {
		output string
		want   []string
	}{
		"official Windows build": {nginxWindowsVersion, []string{filepath.Join(prefix, "logs"), filepath.Join(prefix, "temp")}},
		// A build from source with the defaults: logs\ only; temp files go in the prefix itself.
		"default build": {"nginx version: nginx/1.24.0\nconfigure arguments: --prefix=/usr/local/nginx --with-http_ssl_module\n", []string{filepath.Join(prefix, "logs")}},
		// A system package writes to absolute paths its package creates.
		"system package": {"nginx version: nginx/1.20.1\nconfigure arguments: --prefix=/usr/share/nginx --sbin-path=/usr/sbin/nginx --error-log-path=/var/log/nginx/error.log --http-log-path=/var/log/nginx/access.log --http-client-body-temp-path=/var/lib/nginx/tmp/client_body --http-proxy-temp-path=/var/lib/nginx/tmp/proxy --http-fastcgi-temp-path=/var/lib/nginx/tmp/fastcgi --http-uwsgi-temp-path=/var/lib/nginx/tmp/uwsgi --http-scgi-temp-path=/var/lib/nginx/tmp/scgi --pid-path=/run/nginx.pid\n", nil},
		// Paths that climb out of the prefix are not followed.
		"outside the prefix": {"nginx version: nginx/1.24.0\nconfigure arguments: --error-log-path=../shared/error.log --pid-path=../run/nginx.pid --http-log-path=/var/log/access.log\n", nil},
		"not nginx":          {"bash: nginx: command not found\n", nil},
	}
	for name, tc := range cases {
		if got := nginxRuntimeDirsFrom(tc.output, prefix); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if got := nginxRuntimeDirsFrom(nginxWindowsVersion, ""); got != nil {
		t.Errorf("no prefix: %v", got)
	}
}

// fakeNginx is a program that prints the Windows build's options for -V and
// records the arguments of any other run.
func fakeNginx(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake nginx is a shell script")
	}
	bin := filepath.Join(dir, "nginx")
	script := "#!/bin/sh\nif [ \"$1\" = -V ]; then cat >&2 <<'EOF'\n" + nginxWindowsVersion + "EOF\nexit 0\nfi\necho \"ran $*\" >> \"" + filepath.Join(dir, "runs.txt") + "\"\nif [ ! -d logs ]; then echo 'could not open error log' >&2; exit 1; fi\necho 'syntax is ok' >&2\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// Saving the settings creates the missing log and temp directories, and the
// test run before them finds them; directories already there are left alone.
func TestNginxRuntimeDirsCreatedOnSaveAndBeforeRuns(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "nginx")
	if err := os.MkdirAll(filepath.Join(prefix, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := fakeNginx(t, prefix)
	c := testConnector(t, nil)
	out, err := c.NginxSet(NginxConfig{Type: "nginx", Bin: bin})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(prefix, "logs"), filepath.Join(prefix, "temp")}
	if got, _ := out["created_dirs"].([]string); !reflect.DeepEqual(got, want) {
		t.Fatalf("created on save: %v (%v)", out["created_dirs"], out["dirs_error"])
	}
	for _, dir := range want {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("%s: %v", dir, err)
		}
	}
	// A copy that lost them again: the test run puts them back and says so.
	if err := os.RemoveAll(filepath.Join(prefix, "logs")); err != nil {
		t.Fatal(err)
	}
	res, err := c.NginxExec(proto.NginxExecPayload{Op: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if res["ok"] != true || !strings.Contains(res["output"].(string), "已创建 nginx 运行需要的目录："+filepath.Join(prefix, "logs")) || !strings.Contains(res["output"].(string), "syntax is ok") {
		t.Fatalf("test run: %+v", res)
	}
	// Nothing to create: no note.
	res, err = c.NginxExec(proto.NginxExecPayload{Op: "test"})
	if err != nil || strings.Contains(res["output"].(string), "已创建") {
		t.Fatalf("second test run: %+v %v", res, err)
	}
	// Uploading the program into its folder does the same.
	if err := os.RemoveAll(filepath.Join(prefix, "temp")); err != nil {
		t.Fatal(err)
	}
	created, err := ensureNginxRuntimeDirs(c.nginxCfg().Resolved())
	if err != nil || !reflect.DeepEqual(created, []string{filepath.Join(prefix, "temp")}) {
		t.Fatalf("created: %v %v", created, err)
	}
	// A Crest proxy is not nginx.
	if created, err := ensureNginxRuntimeDirs(NginxConfig{Type: "crest", Bin: bin, Prefix: prefix}); created != nil || err != nil {
		t.Fatalf("crest: %v %v", created, err)
	}
}
