package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExistingNacosMetadataAndRestartValidation(t *testing.T) {
	home := t.TempDir()
	for _, dir := range []string{"target", "conf", "bin"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	jar := filepath.Join(home, "target", "nacos-server.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "bin", "startup.sh"), []byte("MODE=standalone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	properties := filepath.Join(home, "conf", "application.properties")
	for _, tc := range []struct {
		data  string
		major int
		port  int
	}{
		{"server.port=8850\n", 2, 8850},
		{"# server.port=8850\nnacos.server.main.port=9850\nnacos.console.port=8088\n", 3, 9850},
		{"nacos.console.port=8088\n", 3, 8848},
		{"custom.property=true\n", 0, 8848},
	} {
		if err := os.WriteFile(properties, []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		gotHome, major, port := nacosExistingMetadata(jar)
		if gotHome != home || major != tc.major || port != tc.port {
			t.Fatalf("metadata %q: home=%q major=%d port=%d", tc.data, gotHome, major, port)
		}
	}
	spec := &ServiceSpec{Name: "nacos", Kind: "nacos", NacosMajor: 3, JarPath: jar, WorkDir: home, HealthCheck: &HealthCheck{Type: "tcp", Target: "8848"}}
	if err := validateExistingNacos(spec); err != nil {
		t.Fatal(err)
	}
	spec.NacosMajor = 0
	if err := validateExistingNacos(spec); err == nil {
		t.Fatal("unknown Nacos version accepted")
	}
	spec.NacosMajor = 3
	spec.HealthCheck.Target = "0"
	if err := validateExistingNacos(spec); err == nil {
		t.Fatal("invalid main port accepted")
	}
}
