//go:build !windows

package agent

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// 并发读写反代配置：NginxSet 换指针 vs NginxGet/nginxResolved 读
func TestNginxConfigConcurrency(t *testing.T) {
	c := testConnector(t, nil)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, _ = c.NginxGet()
				_, _ = c.nginxResolved()
			}
		}()
	}
	for i := 0; i < 50; i++ {
		_, _ = c.NginxSet(NginxConfig{Type: "crest", Bin: filepath.Join("d", "crest")})
		_, _ = c.NginxSet(NginxConfig{Bin: filepath.Join("d", "nginx")})
	}
	close(stop)
	wg.Wait()
}

// 并发操作 supervisor 与 manager
func TestSupervisorConcurrency(t *testing.T) {
	paths := NewPaths(t.TempDir())
	_ = paths.EnsureDirs()
	spec := &ServiceSpec{
		Name: "c1", JarPath: filepath.Join(paths.Base, "x.jar"),
		Exec:    []string{"/bin/sh", "-c", "sleep 30"},
		Restart: RestartPolicy{Enabled: true, BackoffSeconds: 1},
	}
	cfg := &AgentConfig{}
	mgr := NewManager(cfg, paths)
	if err := mgr.Add(spec); err != nil {
		t.Fatal(err)
	}
	sup, _ := mgr.Get("c1")
	_ = sup.Start()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = mgr.List()
				_ = sup.Status()
				_ = sup.Spec()
			}
		}()
	}
	for i := 0; i < 3; i++ {
		_ = sup.Restart()
		time.Sleep(50 * time.Millisecond)
		s := *spec
		s.Label = "改动"
		_, _ = mgr.Upsert(&s)
	}
	close(stop)
	wg.Wait()
	_ = sup.Stop()
}

// 前端目录并发读 + 修改 spec
func TestScopeConcurrency(t *testing.T) {
	web := t.TempDir()
	spec := testSpec(t, web)
	c := testConnector(t, spec)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = c.ListFiles("app", "web:0")
				_, _ = c.ListFiles("app", "")
			}
		}()
	}
	for i := 0; i < 30; i++ {
		sup, _ := c.mgr.Get("app")
		s := *sup.Spec()
		s.WebDirs = []string{web}
		_, _ = c.mgr.Upsert(&s)
	}
	wg.Wait()
	_ = proto.FilePathPayload{}
}
