package agent

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestBinaryServiceInstallRegistersForegroundServices(t *testing.T) {
	for _, kind := range []string{"redis", "minio", "rustfs"} {
		t.Run(kind, func(t *testing.T) {
			skipTrialRun(t)
			paths := NewPaths(t.TempDir())
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			cfg := &AgentConfig{}
			mgr := NewManager(cfg, paths)
			connector, err := NewConnector(cfg, mgr, paths)
			if err != nil {
				t.Fatal(err)
			}
			p := proto.BinaryServiceInstallPayload{Name: "service", Kind: kind, Bind: "127.0.0.1", Port: 6379, ConsolePort: 9001, Size: 16, TransferID: "test", AutoStart: true}
			result, err := connector.BinaryServiceInstall(p, func(_, dst, _ string, _ int64, _ string) error {
				return os.WriteFile(dst, mockProgram(), 0o600)
			})
			if err != nil {
				t.Fatal(err)
			}
			if result["kind"] != kind || result["started"] != false || result["password"] == "" {
				t.Fatalf("unexpected result: %+v", result)
			}
			sup, err := mgr.Get("service")
			if err != nil {
				t.Fatal(err)
			}
			spec := sup.Spec()
			if spec.Kind != kind || !spec.AutoStart || spec.WorkDir != filepath.Join(paths.AppsDir(), "service") || len(spec.Exec) == 0 || spec.HealthCheck.Target != "127.0.0.1:6379" {
				t.Fatalf("invalid supervised service: %+v", spec)
			}
			if _, err := os.Stat(spec.Exec[0]); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(result["data_dir"].(string), spec.WorkDir) {
				t.Fatal("persistent data was placed inside the editable program tree")
			}
			if kind == "redis" {
				config, err := os.ReadFile(filepath.Join(spec.WorkDir, "redis.conf"))
				if err != nil || !strings.Contains(string(config), "daemonize no") || !strings.Contains(string(config), "requirepass "+result["password"].(string)) {
					t.Fatalf("Redis foreground config or secret missing: %v", err)
				}
			} else if result["username"] == "" || len(spec.Env) != 2 || !strings.Contains(strings.Join(spec.Exec, " "), result["data_dir"].(string)) {
				t.Fatalf("object storage credentials or volume missing: %+v %+v", result, spec)
			}
			if _, err := connector.BinaryServiceInstall(p, nil); err == nil {
				t.Fatal("duplicate install replaced an existing service")
			}
		})
	}
}

func TestBinaryServiceInstallStartsRedisWhenAvailable(t *testing.T) {
	redisBin, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server is not installed")
	}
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
	mgr := NewManager(cfg, paths)
	connector, err := NewConnector(cfg, mgr, paths)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(redisBin)
	if err != nil {
		t.Fatal(err)
	}
	p := proto.BinaryServiceInstallPayload{Name: "real-redis", Kind: "redis", Bind: "127.0.0.1", Port: port, Size: info.Size(), TransferID: "test", Start: true}
	result, err := connector.BinaryServiceInstall(p, func(_, dst, _ string, _ int64, _ string) error {
		data, err := os.ReadFile(redisBin)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o755)
	})
	if err != nil {
		t.Fatal(err)
	}
	sup, err := mgr.Get(p.Name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Stop() })
	if result["start_error"] != nil {
		t.Fatalf("Redis did not start: %+v", result)
	}
	var conn net.Conn
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("Redis did not listen: %v; status=%+v", err, sup.Status())
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprintf(conn, "AUTH %s\r\nPING\r\n", result["password"]); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 128)
	n, err := conn.Read(buf)
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	if !strings.Contains(string(buf[:n]), "+OK") {
		t.Fatalf("Redis rejected generated credential: %q", buf[:n])
	}
}

func TestBinaryServiceInstallRejectsInvalidCredentials(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	mgr := NewManager(cfg, paths)
	connector, err := NewConnector(cfg, mgr, paths)
	if err != nil {
		t.Fatal(err)
	}
	p := proto.BinaryServiceInstallPayload{Name: "service", Kind: "redis", Bind: "127.0.0.1", Port: 6379, Size: 16, Password: "bad spaces", TransferID: "test"}
	if _, err := connector.BinaryServiceInstall(p, nil); err == nil {
		t.Fatal("unsafe Redis password was accepted")
	}
	if _, err := os.Stat(filepath.Join(paths.AppsDir(), "service")); !os.IsNotExist(err) {
		t.Fatalf("failed install left program files: %v", err)
	}
}
