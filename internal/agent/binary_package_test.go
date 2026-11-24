package agent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func setInstallTarget(t *testing.T, system, arch string) {
	t.Helper()
	oldOS, oldArch := installOS, installArch
	installOS, installArch = system, arch
	t.Cleanup(func() { installOS, installArch = oldOS, oldArch })
}

func elfProgram(machine byte) string {
	head := make([]byte, 64)
	copy(head, "\x7fELF\x02\x01\x01")
	head[16], head[18] = 2, machine
	return string(head)
}

// mockProgram returns content the Agent accepts as a program on this host.
func mockProgram() []byte {
	switch installOS {
	case "windows":
		return []byte("MZ mock executable")
	case "linux":
		if installArch == "arm64" {
			return []byte(elfProgram(183))
		}
		return []byte(elfProgram(62))
	}
	return []byte("\xcf\xfa\xed\xfe mock executable")
}

// skipTrialRun is for installs whose program is not a real executable.
func skipTrialRun(t *testing.T) {
	t.Helper()
	old := trialProgram
	trialProgram = func(string, string, string, []string) error { return nil }
	t.Cleanup(func() { trialProgram = old })
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for name, data := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(data))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func buildTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	w := tar.NewWriter(gz)
	for name, data := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(data))
	}
	_ = w.Close()
	_ = gz.Close()
	return out.Bytes()
}

func installBinary(t *testing.T, p proto.BinaryServiceInstallPayload, upload []byte) (*Connector, map[string]any, error) {
	t.Helper()
	return installBinaryIn(t, t.TempDir(), p, upload)
}

func installBinaryIn(t *testing.T, base string, p proto.BinaryServiceInstallPayload, upload []byte) (*Connector, map[string]any, error) {
	t.Helper()
	skipTrialRun(t)
	paths := NewPaths(base)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	connector, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	p.Name, p.Bind, p.Port, p.Size, p.TransferID = "service", "127.0.0.1", 6380, 16, "test"
	result, err := connector.BinaryServiceInstall(p, func(_, dst, _ string, _ int64, _ string) error {
		return os.WriteFile(dst, upload, 0o600)
	})
	if err != nil {
		// A rejected upload must leave neither program files nor staging data.
		entries, readErr := os.ReadDir(paths.AppsDir())
		if readErr != nil && !os.IsNotExist(readErr) || len(entries) != 0 {
			t.Fatalf("failed install left files: %v %v", entries, readErr)
		}
		if _, getErr := connector.mgr.Get("service"); getErr == nil {
			t.Fatal("failed install registered a service")
		}
	}
	return connector, result, err
}

const cdmSampleIni = "# 示例\r\nport 6379\r\n#bind 0.0.0.0\r\nbind 0.0.0.0\r\n#requirepass \r\ndaemonize yes\r\ndir /opt/dmncdb/cdm/instances/instance_6379/\r\nlogfile /opt/dmncdb/cdm/log/cdm.log\r\nsave 3600 1\r\nappendonly no\r\n"

func cdmRPM(t *testing.T, program string) []byte {
	return buildRPM(t, "gzip", buildCpio(
		cpioEntry{name: "./opt/dmncdb/cdm/bin/cdm_server", mode: 0o100755, data: program},
		cpioEntry{name: "./opt/dmncdb/cdm/bin/cdm_server.key", mode: 0o100644, data: "default license"},
		cpioEntry{name: "./opt/dmncdb/cdm/bin/scripts/cdm_service_installer.sh", mode: 0o100755, data: "#!/bin/sh\nexit 1\n"},
		cpioEntry{name: "./opt/dmncdb/cdm/conf/config_templates/cdm_server.ini", mode: 0o100644, data: cdmSampleIni},
		cpioEntry{name: "./opt/dmncdb/cdm/thirdparty/redis-cli", mode: 0o100755, data: "cli"},
	))
}

func TestCDMInstallFromRPM(t *testing.T) {
	setInstallTarget(t, "linux", "amd64")
	c, result, err := installBinary(t, proto.BinaryServiceInstallPayload{Kind: "cdm", AutoStart: true, License: []byte("bought license")}, cdmRPM(t, elfProgram(62)))
	if err != nil {
		t.Fatal(err)
	}
	sup, err := c.mgr.Get("service")
	if err != nil {
		t.Fatal(err)
	}
	spec, app := sup.Spec(), filepath.Join(c.paths.AppsDir(), "service")
	home := filepath.Join(app, "cdm")
	if spec.Kind != "redis" || spec.Label != "达梦新云 CDM" || spec.WorkDir != app || spec.HealthCheck.Target != "127.0.0.1:6380" ||
		strings.Join(spec.Exec, "|") != filepath.Join(home, "bin", "cdm_server")+"|"+filepath.Join(app, "cdm_server.ini") {
		t.Fatalf("unexpected service: %+v", spec)
	}
	password, _ := result["password"].(string)
	if !strings.HasPrefix(password, "Jp_") || len(password) < 20 {
		t.Fatalf("unexpected generated password %q", password)
	}
	raw, err := os.ReadFile(filepath.Join(app, "cdm_server.ini"))
	if err != nil {
		t.Fatal(err)
	}
	config := string(raw)
	for _, want := range []string{"\nbind 127.0.0.1\n", "\nport 6380\n", "\ndaemonize no\n", "\ndir " + result["data_dir"].(string) + "\n", "\nrequirepass " + password + "\n",
		"logfile " + home + "/log/cdm.log\n", "save 3600 1\n", "appendonly no\n", "#bind 0.0.0.0\n", "# 示例\n"} {
		if !strings.Contains(config, want) {
			t.Fatalf("configuration misses %q:\n%s", want, config)
		}
	}
	for _, unwanted := range []string{"daemonize yes", "port 6379", "\nbind 0.0.0.0", "/opt/dmncdb", "\r"} {
		if strings.Contains(config, unwanted) {
			t.Fatalf("configuration still contains %q:\n%s", unwanted, config)
		}
	}
	for rel, want := range map[string]string{"bin/cdm_server.key": "bought license", "bin/cdm_server.key.bak": "default license"} {
		if got, err := os.ReadFile(filepath.Join(home, rel)); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", rel, got, err)
		}
	}
	if strings.HasPrefix(result["data_dir"].(string), app) {
		t.Fatal("data directory is inside the program tree")
	}
	if _, err := LoadServiceSpec(filepath.Join(c.paths.ServicesDir(), "service.yaml")); err != nil {
		t.Fatalf("saved service cannot be loaded again: %v", err)
	}
}

func TestCDMInstallFromArchivesKeepsPackagedLicense(t *testing.T) {
	setInstallTarget(t, "linux", "arm64")
	files := func(prefix string) map[string]string {
		return map[string]string{prefix + "bin/cdm_server": elfProgram(183), prefix + "bin/cdm_server.key": "default license", prefix + "conf/cdm_server.ini": "port 1\n"}
	}
	for name, upload := range map[string][]byte{
		"tgz of install dir": buildTarGz(t, files("cdm/")), "tgz of full path": buildTarGz(t, files("opt/dmncdb/cdm/")),
		"tgz of contents": buildTarGz(t, files("")), "zip of install dir": buildZip(t, files("cdm/")), "zip of contents": buildZip(t, files("")),
	} {
		t.Run(name, func(t *testing.T) {
			c, _, err := installBinary(t, proto.BinaryServiceInstallPayload{Kind: "cdm"}, upload)
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(c.paths.AppsDir(), "service", "cdm")
			if got, err := os.ReadFile(filepath.Join(home, "bin", "cdm_server.key")); err != nil || string(got) != "default license" {
				t.Fatalf("packaged license changed: %q %v", got, err)
			}
			if info, err := os.Stat(filepath.Join(home, "bin", "cdm_server")); err != nil || info.Mode().Perm()&0o100 == 0 {
				t.Fatalf("server is not executable: %v", err)
			}
			if entries, err := os.ReadDir(filepath.Join(c.paths.AppsDir())); err != nil || len(entries) != 1 {
				t.Fatalf("staging data left behind: %v %v", entries, err)
			}
		})
	}
}

func TestCDMInstallWithoutSampleWritesMinimalConfig(t *testing.T) {
	setInstallTarget(t, "linux", "amd64")
	c, _, err := installBinary(t, proto.BinaryServiceInstallPayload{Kind: "cdm", Password: "Chosen_pass1"}, buildTarGz(t, map[string]string{"cdm/bin/cdm_server": elfProgram(62), "cdm/doc/a": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(c.paths.AppsDir(), "service", "cdm_server.ini"))
	if err != nil || !strings.Contains(string(config), "requirepass Chosen_pass1\n") || !strings.Contains(string(config), "daemonize no\n") {
		t.Fatalf("unexpected configuration %q %v", config, err)
	}
}

func TestCDMInstallRejections(t *testing.T) {
	setInstallTarget(t, "linux", "amd64")
	valid := cdmRPM(t, elfProgram(62))
	for name, tc := range map[string]struct {
		p      proto.BinaryServiceInstallPayload
		upload []byte
		want   string
	}{
		"other cpu":       {proto.BinaryServiceInstallPayload{Kind: "cdm"}, cdmRPM(t, elfProgram(183)), "ARM64"},
		"bare program":    {proto.BinaryServiceInstallPayload{Kind: "cdm"}, []byte(elfProgram(62)), "安装包"},
		"unrelated rpm":   {proto.BinaryServiceInstallPayload{Kind: "cdm"}, buildRPM(t, "gzip", buildCpio(cpioEntry{name: "./usr/bin/x", mode: 0o100755, data: "x"})), "bin/cdm_server"},
		"program not bin": {proto.BinaryServiceInstallPayload{Kind: "cdm"}, buildTarGz(t, map[string]string{"a/x": "1", "a/sbin/cdm_server": elfProgram(62)}), "bin/cdm_server"},
		"spaces in data":  {proto.BinaryServiceInstallPayload{Kind: "cdm", DataDir: filepath.Join(t.TempDir(), "my data")}, valid, "空格"},
		"unsafe password": {proto.BinaryServiceInstallPayload{Kind: "cdm", Password: "bad pass\nport 1"}, valid, "密码"},
		"huge license":    {proto.BinaryServiceInstallPayload{Kind: "cdm", License: make([]byte, maxLicenseSize+1)}, valid, "32 KB"},
		"redis license":   {proto.BinaryServiceInstallPayload{Kind: "redis", License: []byte("x")}, mockProgram(), "CDM"},
		"damaged rpm":     {proto.BinaryServiceInstallPayload{Kind: "cdm"}, valid[:len(valid)-20], "解压"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := installBinary(t, tc.p, tc.upload); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
	setInstallTarget(t, "windows", "amd64")
	if _, _, err := installBinary(t, proto.BinaryServiceInstallPayload{Kind: "cdm"}, valid); err == nil || !strings.Contains(err.Error(), "Linux") {
		t.Fatalf("CDM was accepted on Windows: %v", err)
	}
}

func TestBinaryServiceInstallFromPackages(t *testing.T) {
	for name, tc := range map[string]struct {
		system, kind string
		upload       func(t *testing.T) []byte
		files        map[string]string
	}{
		"redis rpm": {"linux", "redis", func(t *testing.T) []byte {
			return buildRPM(t, "gzip", buildCpio(
				cpioEntry{name: "./usr/bin/redis-server", mode: 0o100755, data: elfProgram(62)},
				cpioEntry{name: "./usr/bin/redis-sentinel", mode: 0o120777, data: "redis-server"},
				cpioEntry{name: "./usr/share/doc/redis/redis-server", mode: 0o100644, data: "doc"}))
		}, map[string]string{"redis": elfProgram(62)}},
		"redis tgz": {"linux", "redis", func(t *testing.T) []byte {
			return buildTarGz(t, map[string]string{"redis-8/src/redis-server": elfProgram(62), "redis-8/src/server.c": "int main"})
		}, map[string]string{"redis": elfProgram(62)}},
		"redis windows zip": {"windows", "redis", func(t *testing.T) []byte {
			return buildZip(t, map[string]string{"Redis-x64/redis-server.exe": "MZ redis", "Redis-x64/msys-2.0.dll": "MZ dll", "Redis-x64/redis.conf": "port 1"})
		}, map[string]string{"redis": "MZ redis", "msys-2.0.dll": "MZ dll"}},
		"rustfs zip": {"linux", "rustfs", func(t *testing.T) []byte {
			return buildZip(t, map[string]string{"rustfs": elfProgram(62)})
		}, map[string]string{"rustfs": elfProgram(62)}},
	} {
		t.Run(name, func(t *testing.T) {
			setInstallTarget(t, tc.system, "amd64")
			c, _, err := installBinary(t, proto.BinaryServiceInstallPayload{Kind: tc.kind, ConsolePort: 9001}, tc.upload(t))
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(c.paths.AppsDir(), "service", "bin")
			entries, err := os.ReadDir(bin)
			if err != nil || len(entries) != len(tc.files) {
				t.Fatalf("installed %v, want %d files (%v)", entries, len(tc.files), err)
			}
			for file, want := range tc.files {
				if file == tc.kind {
					file += exeSuffix()
				}
				if got, err := os.ReadFile(filepath.Join(bin, file)); err != nil || string(got) != want {
					t.Fatalf("%s = %q, %v", file, got, err)
				}
			}
		})
	}
}

func TestBinaryServiceInstallExplainsWrongUploads(t *testing.T) {
	setInstallTarget(t, "linux", "amd64")
	source := map[string]string{"redis-8.0.6/src/server.c": "int main", "redis-8.0.6/Makefile": "all:"}
	for name, tc := range map[string]struct {
		upload []byte
		want   string
	}{
		"source tarball": {buildTarGz(t, source), "源码包"},
		"source zip":     {buildZip(t, source), "源码包"},
		"other package":  {buildZip(t, map[string]string{"a/readme": "x"}), "redis-server"},
		"windows exe":    {[]byte("MZ program for windows"), "Windows"},
		"mac program":    {[]byte("\xcf\xfa\xed\xfe program for mac"), "macOS"},
		"arm program":    {[]byte(elfProgram(183)), "ARM64"},
		"text file":      {[]byte("just some text in a file"), "不是可执行程序"},
		"empty file":     {nil, "不是可执行程序"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := installBinary(t, proto.BinaryServiceInstallPayload{Kind: "redis"}, tc.upload); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// A real Redis stands in for cdm_server: both read the same directive syntax,
// so this checks that the generated configuration starts a foreground server
// on the chosen port with the generated password.
func TestCDMInstallStartsCompatibleServer(t *testing.T) {
	redisBin, err := exec.LookPath("redis-server")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("redis-server is not installed")
	}
	setInstallTarget(t, "linux", "amd64")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}
	sample := "port 6379\ndaemonize yes\ndir /opt/dmncdb/cdm/instances/\nappendonly no\nsave 3600 1\n"
	upload := buildRPM(t, "gzip", buildCpio(
		cpioEntry{name: "./opt/dmncdb/cdm/bin/cdm_server", mode: 0o100755, data: "#!/bin/sh\nexec '" + redisBin + "' \"$@\"\n"},
		cpioEntry{name: "./opt/dmncdb/cdm/conf/config_templates/cdm_server.ini", mode: 0o100644, data: sample}))
	p := proto.BinaryServiceInstallPayload{Name: "cdm", Kind: "cdm", Bind: "127.0.0.1", Port: port, Size: int64(len(upload)), TransferID: "test", Start: true}
	result, err := c.BinaryServiceInstall(p, func(_, dst, _ string, _ int64, _ string) error { return os.WriteFile(dst, upload, 0o600) })
	if err != nil {
		t.Fatal(err)
	}
	sup, err := c.mgr.Get("cdm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Stop() })
	if result["started"] != true {
		t.Fatalf("not started: %+v", result)
	}
	var conn net.Conn
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if conn, err = net.DialTimeout("tcp", listener.Addr().String(), 200*time.Millisecond); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("server did not listen: %v; status=%+v", err, sup.Status())
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "PING\r\nAUTH %s\r\nCONFIG GET dir\r\n", result["password"])
	var reply []byte
	buf := make([]byte, 512)
	for !strings.Contains(string(reply), "cache") {
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("reply %q: %v", reply, err)
		}
		reply = append(reply, buf[:n]...)
	}
	if !strings.HasPrefix(string(reply), "-NOAUTH") || !strings.Contains(string(reply), "+OK") {
		t.Fatalf("password is not enforced: %q", reply)
	}
	if status := sup.Status(); status.State != StateRunning {
		t.Fatalf("supervisor lost the foreground process: %+v", status)
	}
}
