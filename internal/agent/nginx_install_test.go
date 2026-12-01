package agent

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func zipOf(t *testing.T, files map[string]string, modes map[string]os.FileMode) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if m, ok := modes[name]; ok {
			mode = m
		}
		header.SetMode(mode)
		f, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeNginxScript prints the Windows build's options for -V, like nginx.
func fakeNginxScript() string {
	return "#!/bin/sh\nif [ \"$1\" = -V ]; then cat >&2 <<'EOF'\n" + nginxWindowsVersion + "EOF\nfi\n"
}

func installPayload(dir, kind string, extract, overwrite bool) proto.PutFilePayload {
	return proto.PutFilePayload{Dest: "install", Path: dir, ProxyType: kind, Extract: extract, Overwrite: overwrite, FileID: "0123456789abcdef.bin", TransferID: "test"}
}

// The official zip goes into the install directory without its outer folder;
// the paths are set and the log and temp folders it lacks are created. A
// directory that has files is written into only when confirmed.
func TestNginxInstallFromOfficialZip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake nginx is a shell script")
	}
	c := testConnector(t, nil)
	dir := filepath.Join(t.TempDir(), "nginx")
	pkg := zipOf(t, map[string]string{
		"nginx-1.26.2/nginx":           fakeNginxScript(),
		"nginx-1.26.2/conf/nginx.conf": "events {}\n",
		"nginx-1.26.2/html/index.html": "<h1>hi</h1>\n",
	}, map[string]os.FileMode{"nginx-1.26.2/nginx": 0o755})
	out, err := c.NginxPutFile(installPayload(dir, "nginx", true, false), webTestUpload(pkg))
	if err != nil {
		t.Fatal(err)
	}
	config, _ := out["config"].(NginxConfig)
	if out["result"] != "installed" || out["installed"] != filepath.Join(dir, "nginx") || config.Bin != filepath.Join(dir, "nginx") || config.Prefix != dir || config.ConfDir != filepath.Join(dir, "conf") {
		t.Fatalf("install result: %+v", out)
	}
	if got, _ := out["created_dirs"].([]string); !reflect.DeepEqual(got, []string{filepath.Join(dir, "logs"), filepath.Join(dir, "temp")}) {
		t.Fatalf("created dirs: %v (%v)", out["created_dirs"], out["dirs_error"])
	}
	if data, err := os.ReadFile(filepath.Join(dir, "conf", "nginx.conf")); err != nil || string(data) != "events {}\n" {
		t.Fatalf("outer folder kept or config missing: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "nginx-1.26.2")); !os.IsNotExist(err) {
		t.Fatalf("outer folder extracted: %v", err)
	}

	// Again into the same directory: asked first, and nothing is touched.
	if err := os.WriteFile(filepath.Join(dir, "conf", "nginx.conf"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = c.NginxPutFile(installPayload(dir, "nginx", true, false), webTestUpload(pkg))
	if err != nil || out["result"] != "not_empty" || out["path"] != dir || out["entries"].(int) < 4 {
		t.Fatalf("not empty: %+v %v", out, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "conf", "nginx.conf")); string(data) != "mine\n" {
		t.Fatal("a directory with files was written into without confirmation")
	}
	// Confirmed: the package's files replace those of the same name.
	out, err = c.NginxPutFile(installPayload(dir, "nginx", true, true), webTestUpload(pkg))
	if err != nil || out["result"] != "installed" {
		t.Fatalf("overwrite: %+v %v", out, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "conf", "nginx.conf")); string(data) != "events {}\n" {
		t.Fatal("overwrite did not replace the file")
	}
}

func TestNginxInstallRefusesAndCleansUp(t *testing.T) {
	c := testConnector(t, nil)
	base := t.TempDir()
	// A package without the program: the directory made for it goes again.
	dir := filepath.Join(base, "nginx")
	pkg := zipOf(t, map[string]string{"nginx-1.26.2/conf/nginx.conf": "events {}\n"}, nil)
	if _, err := c.NginxPutFile(installPayload(dir, "nginx", true, false), webTestUpload(pkg)); err == nil || !strings.Contains(err.Error(), "安装包里没有 nginx") {
		t.Fatalf("missing program: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("failed install left its directory: %v", err)
	}
	if c.cfg.Nginx != nil {
		t.Fatalf("failed install saved paths: %+v", c.cfg.Nginx)
	}
	for _, bad := range []string{"nginx", "relative/nginx", string(filepath.Separator)} {
		if _, err := c.NginxPutFile(installPayload(bad, "nginx", true, false), webTestUpload(pkg)); err == nil {
			t.Errorf("install directory %q accepted", bad)
		}
	}
	if _, err := c.NginxPutFile(installPayload(dir, "apache", true, false), webTestUpload(pkg)); err == nil {
		t.Error("unknown proxy type accepted")
	}
	// A file where the directory should be.
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NginxPutFile(installPayload(file, "nginx", true, true), webTestUpload(pkg)); err == nil {
		t.Error("a file taken for the install directory")
	}
}

// Crest is one program: it goes into the directory and its config file is
// expected beside it.
func TestNginxInstallSingleProgram(t *testing.T) {
	c := testConnector(t, nil)
	dir := filepath.Join(t.TempDir(), "crest")
	out, err := c.NginxPutFile(installPayload(dir, "crest", false, false), webTestUpload([]byte("crest program")))
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "crest"+exeSuffix())
	config, _ := out["config"].(NginxConfig)
	if out["result"] != "installed" || config.Type != "crest" || config.Bin != program || config.ConfFile != filepath.Join(dir, "crest.yml") {
		t.Fatalf("crest install: %+v", out)
	}
	if data, err := os.ReadFile(program); err != nil || string(data) != "crest program" {
		t.Fatalf("program: %q %v", data, err)
	}
}

// Starting reports a program that stops at once, with what it said, and takes
// one still running after a moment as started.
func TestNginxStartReportsFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake nginx is a shell script")
	}
	defer func(settle time.Duration) { nginxStartSettle = settle }(nginxStartSettle)
	nginxStartSettle = 300 * time.Millisecond
	dir := t.TempDir()
	c := testConnector(t, nil)
	start := func(script string) map[string]any {
		t.Helper()
		bin := filepath.Join(dir, "nginx")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nif [ \"$1\" = -V ]; then exit 0; fi\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
		c.cfg.Nginx = &NginxConfig{Type: "nginx", Bin: bin, Prefix: dir}
		out, err := c.NginxExec(proto.NginxExecPayload{Op: "start"})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := start("echo 'nginx: [emerg] bind() to 0.0.0.0:80 failed (10013: An attempt was made to access a socket)' >&2\nexit 1\n"); out["ok"] != false || !strings.Contains(out["output"].(string), "bind() to 0.0.0.0:80 failed") || out["error"] == nil {
		t.Fatalf("failed start: %+v", out)
	}
	// nginx on Windows stays in the foreground.
	began := time.Now()
	if out := start("sleep 5\n"); out["ok"] != true || !strings.Contains(out["output"].(string), "已在后台启动") || time.Since(began) > 3*time.Second {
		t.Fatalf("foreground start: %+v after %v", out, time.Since(began))
	}
	// nginx on Linux hands over to its master and its launcher exits.
	if out := start("exit 0\n"); out["ok"] != true || !strings.Contains(out["output"].(string), "已在后台启动") {
		t.Fatalf("daemon start: %+v", out)
	}
}
