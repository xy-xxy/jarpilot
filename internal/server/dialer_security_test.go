package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDialTLSConfigForOptionalMode(t *testing.T) {
	if cfg, err := dialTLSConfig(&Config{}); err != nil || cfg == nil || cfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("optional TLS config = %#v, %v", cfg, err)
	}
	cfg, err := dialTLSConfig(&Config{DialTLS: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || cfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("TLS config = %#v; want TLS 1.2 minimum", cfg)
	}
}

func TestDialTLSConfigTrustsExactAgentCertificateWithoutCA(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	certPath := filepath.Join(t.TempDir(), "agent.crt")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := dialTLSConfig(&Config{DialTLSCAFile: certPath})
	if err != nil {
		t.Fatal(err)
	}
	address := server.Listener.Addr().String()
	conn, err := tls.DialWithDialer(&net.Dialer{}, "tcp", address, cfg)
	if err != nil {
		t.Fatalf("exact Agent certificate should be trusted: %v", err)
	}
	conn.Close()
	wrong := cfg.Clone()
	wrong.ServerName = "other.example.com"
	if conn, err := tls.DialWithDialer(&net.Dialer{}, "tcp", address, wrong); err == nil {
		conn.Close()
		t.Fatal("accepted certificate for wrong hostname")
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "other"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, publicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	other := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	other.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: privateKey}}}
	other.StartTLS()
	defer other.Close()
	if conn, err := tls.DialWithDialer(&net.Dialer{}, "tcp", other.Listener.Addr().String(), cfg); err == nil {
		conn.Close()
		t.Fatal("accepted a different Agent certificate")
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

func TestRelayTLSConfigVerifiesFinalAgentName(t *testing.T) {
	base := &tls.Config{MinVersion: tls.VersionTLS12}
	for _, tt := range []struct {
		target, want string
	}{
		{"agent.example.com:7720", "agent.example.com"},
		{"192.0.2.5:7720", "192.0.2.5"},
		{"[2001:db8::5]:7720", "2001:db8::5"},
	} {
		t.Run(tt.target, func(t *testing.T) {
			cfg, err := relayTLSConfig(base, tt.target)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ServerName != tt.want || cfg.InsecureSkipVerify || cfg.MinVersion != tls.VersionTLS12 {
				t.Fatalf("relay TLS config = %#v", cfg)
			}
			if base.ServerName != "" {
				t.Fatal("mutated shared TLS config")
			}
		})
	}
	if _, err := relayTLSConfig(base, "agent.example.com"); err == nil {
		t.Fatal("accepted target without port")
	}
}
