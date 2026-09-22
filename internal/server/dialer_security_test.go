package server

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"
)

func TestDialTLSConfigRequiresExplicitMode(t *testing.T) {
	if cfg, err := dialTLSConfig(&Config{}); err != nil || cfg != nil {
		t.Fatalf("disabled TLS = %#v, %v; want nil, nil", cfg, err)
	}
	if _, err := dialTLSConfig(&Config{DialTLSCAFile: "ca.pem"}); err == nil {
		t.Fatal("CA without dial_tls should be rejected")
	}
	cfg, err := dialTLSConfig(&Config{DialTLS: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || cfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("TLS config = %#v; want TLS 1.2 minimum", cfg)
	}
}

func TestDialTLSConfigLoadsCA(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dialTLSConfig(&Config{DialTLS: true, DialTLSCAFile: path}); err == nil {
		t.Fatal("invalid CA should be rejected before dialing")
	}
}
