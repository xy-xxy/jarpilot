package agent

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestJarDeploymentRestoresPreviousVersionAfterHealthFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a shell-based service stub")
	}
	root := t.TempDir()
	jar := filepath.Join(root, "app.jar")
	if err := os.WriteFile(jar, []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "service.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contents, _ := os.ReadFile(jar)
		if string(contents) != "good" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer health.Close()
	spec := &ServiceSpec{Name: "app", JarPath: jar, Exec: []string{script},
		HealthCheck: &HealthCheck{Type: "http", Target: health.URL}, DeployTimeoutSeconds: 3}
	c := testConnector(t, spec)
	sup, _ := c.mgr.Get("app")
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Stop() })
	old := waitState(t, sup, StateRunning, 3*time.Second)
	_, err := c.UpdateJar("app", proto.UpdateJarPayload{TransferID: "test", Restart: true}, func(_, dst, _ string, _ int64, _ string) error {
		return os.WriteFile(dst, []byte("bad"), 0o644)
	})
	if err == nil || !strings.Contains(err.Error(), "已自动回滚") {
		t.Fatalf("health failure did not roll back: %v", err)
	}
	if contents, err := os.ReadFile(jar); err != nil || string(contents) != "good" {
		t.Fatalf("old JAR was not restored: %q %v", contents, err)
	}
	if now := sup.Status(); now.State != StateRunning || now.PID == old.PID {
		t.Fatalf("old service was not restarted: %+v", now)
	}
}

func TestJarDeploymentCanAcknowledgeRestartWithoutHealthWait(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a shell-based service stub")
	}
	root := t.TempDir()
	jar := filepath.Join(root, "app.jar")
	if err := os.WriteFile(jar, []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "service.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer health.Close()
	spec := &ServiceSpec{Name: "app", JarPath: jar, Exec: []string{script}, HealthCheck: &HealthCheck{Type: "http", Target: health.URL}, DeployTimeoutSeconds: 8}
	c := testConnector(t, spec)
	sup, _ := c.mgr.Get("app")
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Stop() })
	waitState(t, sup, StateRunning, 3*time.Second)
	started := time.Now()
	result, err := c.UpdateJar("app", proto.UpdateJarPayload{TransferID: "test", Restart: true, SkipHealthWait: true}, func(_, dst, _ string, _ int64, _ string) error { return os.WriteFile(dst, []byte("new"), 0o644) })
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(started) >= 4*time.Second {
		t.Fatal("JAR update still waited for health verification")
	}
	if result["restarted"] != true || result["verified"] != false {
		t.Fatalf("wrong restart receipt: %+v", result)
	}
	if content, err := os.ReadFile(jar); err != nil || string(content) != "new" {
		t.Fatalf("new JAR was rolled back: %q %v", content, err)
	}
}

func TestJarDeploymentRestoresPreviousVersionAfterProcessFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a shell-based service stub")
	}
	root := t.TempDir()
	jar := filepath.Join(root, "app.jar")
	if err := os.WriteFile(jar, []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "service.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nif grep -q bad \"$1\"; then exit 3; fi\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer health.Close()
	spec := &ServiceSpec{Name: "app", JarPath: jar, Exec: []string{script, jar},
		HealthCheck: &HealthCheck{Type: "http", Target: health.URL}, DeployTimeoutSeconds: 4}
	c := testConnector(t, spec)
	sup, _ := c.mgr.Get("app")
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Stop() })
	waitState(t, sup, StateRunning, 3*time.Second)
	_, err := c.UpdateJar("app", proto.UpdateJarPayload{TransferID: "test", Restart: true}, func(_, dst, _ string, _ int64, _ string) error {
		return os.WriteFile(dst, []byte("bad"), 0o644)
	})
	if err == nil || !strings.Contains(err.Error(), "已自动回滚") {
		t.Fatalf("process failure did not roll back: %v", err)
	}
	if contents, err := os.ReadFile(jar); err != nil || string(contents) != "good" {
		t.Fatalf("old JAR was not restored: %q %v", contents, err)
	}
	if now := sup.Status(); now.State != StateRunning {
		t.Fatalf("old service was not restarted: %+v", now)
	}
}

func TestServiceActionsRejectConcurrentDeployment(t *testing.T) {
	s := NewSupervisor(&ServiceSpec{Name: "app", Exec: []string{"unused"}}, &AgentConfig{}, NewPaths(t.TempDir()))
	if err := s.beginDeployment(); err != nil {
		t.Fatal(err)
	}
	for _, action := range []struct {
		name string
		run  func() error
	}{{"start", s.Start}, {"stop", s.Stop}, {"restart", s.Restart}} {
		if err := action.run(); err == nil || !strings.Contains(err.Error(), "正在发布") {
			t.Errorf("%s was allowed during deployment: %v", action.name, err)
		}
	}
	s.endDeployment()
}
