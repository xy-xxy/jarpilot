package agent

import (
	"archive/zip"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func testClassJar(t *testing.T, path string, major uint16) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, version := range map[string]uint16{"org/example/Main.class": major, "META-INF/versions/21/Optional.class": 65} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		var header [8]byte
		binary.BigEndian.PutUint32(header[:4], 0xCAFEBABE)
		binary.BigEndian.PutUint16(header[6:], version)
		if _, err := w.Write(header[:]); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestJarClassVersionAndJavaVersionParsing(t *testing.T) {
	jar := filepath.Join(t.TempDir(), "app.jar")
	testClassJar(t, jar, 61)
	required, className, warning, err := inspectJarClasses(jar)
	if err != nil || required != 17 || className != "org/example/Main.class" || warning != "" {
		t.Fatalf("class scan required=%d class=%q warning=%q err=%v", required, className, warning, err)
	}
	invalid := filepath.Join(t.TempDir(), "invalid.jar")
	if err := os.WriteFile(invalid, []byte("not a jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := inspectJarClasses(invalid); err == nil {
		t.Fatal("invalid JAR archive was accepted")
	}
	for _, tc := range []struct {
		text string
		want int
	}{
		{`java version "1.8.0_402"`, 8},
		{`openjdk version "11.0.23" 2024-04-16`, 11},
		{`openjdk version "17.0.12" 2024-07-16`, 17},
		{`openjdk 21.0.4 2024-07-16`, 21},
	} {
		if got, err := parseJavaMajor(tc.text); err != nil || got != tc.want {
			t.Fatalf("version %q got=%d err=%v", tc.text, got, err)
		}
	}
}

func TestJarPreflightRejectsMismatchBeforeStoppingService(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a shell-based Java stub")
	}
	root := t.TempDir()
	javaHome := filepath.Join(root, "jdk")
	if err := os.MkdirAll(filepath.Join(javaHome, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	java := filepath.Join(javaHome, "bin", "java")
	if err := os.WriteFile(java, []byte("#!/bin/sh\nif [ \"$1\" = -version ]; then echo 'openjdk version \"11.0.2\"' >&2; exit 0; fi\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(root, "app.jar")
	testClassJar(t, jar, 55)
	spec := &ServiceSpec{Name: "app", JarPath: jar, JavaHome: javaHome}
	c := testConnector(t, spec)
	sup, err := c.mgr.Get("app")
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Stop() })
	old := waitState(t, sup, StateRunning, 3*time.Second)
	newJar := filepath.Join(root, "new.jar")
	testClassJar(t, newJar, 61)
	_, err = c.UpdateJar("app", proto.UpdateJarPayload{TransferID: "test"}, func(_, dst, _ string, _ int64, _ string) error {
		return copyFile(newJar, dst)
	})
	if err == nil || !strings.Contains(err.Error(), "需要 Java 17") {
		t.Fatalf("mismatched JAR was accepted: %v", err)
	}
	if got := sup.Status(); got.PID != old.PID || got.State != StateRunning {
		t.Fatalf("old service was interrupted: %+v", got)
	}
	if required, _, _, err := inspectJarClasses(jar); err != nil || required != 11 {
		t.Fatalf("old JAR was replaced: Java %d, %v", required, err)
	}
}
