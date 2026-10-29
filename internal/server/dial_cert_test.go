package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testAgentCRT(t *testing.T) []byte {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "agent"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, privateKey.Public(), privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestDialCertificatePinUpdateAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dial_agents.json")
	ep := "tls://127.0.0.1:1"
	first, second := testAgentCRT(t), testAgentCRT(t)
	d := NewDialer(nil, "", path, nil)
	if err := d.AddWithCertificate(ep, first); err != nil {
		t.Fatal(err)
	}
	if !d.TLSCertificates()[ep] {
		t.Fatal("pinned certificate missing")
	}
	if err := d.SetRebootAllowed(ep, true); err != nil {
		t.Fatal(err)
	}
	if err := d.AddWithCertificate(ep, second); err != nil {
		t.Fatal(err)
	}
	if !d.AllowsReboot(ep) {
		t.Fatal("certificate update changed reboot permission")
	}
	loaded := NewDialer(nil, "", path, nil)
	if len(loaded.List()) != 1 || !loaded.TLSCertificates()[ep] || !loaded.AllowsReboot(ep) {
		t.Fatal("dial certificate or flags were not persisted")
	}
	cfg, err := loaded.endpointTLSConfig(ep)
	if err != nil {
		t.Fatal(err)
	}
	secondBlock, _ := pem.Decode(second)
	firstBlock, _ := pem.Decode(first)
	secondCert, _ := x509.ParseCertificate(secondBlock.Bytes)
	firstCert, _ := x509.ParseCertificate(firstBlock.Bytes)
	verify := func(cert *x509.Certificate) error {
		_, err := cert.Verify(x509.VerifyOptions{Roots: cfg.RootCAs, DNSName: "127.0.0.1", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
		return err
	}
	if err := verify(secondCert); err != nil {
		t.Fatalf("new certificate was not trusted: %v", err)
	}
	if err := verify(firstCert); err == nil {
		t.Fatal("old certificate is still trusted")
	}
	if err := cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{secondCert}}); err != nil {
		t.Fatalf("new leaf was not pinned: %v", err)
	}
	if err := cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{firstCert}}); err == nil {
		t.Fatal("old leaf passed exact pin check")
	}
	if cfg.MinVersion < tls.VersionTLS12 || cfg.InsecureSkipVerify {
		t.Fatal("unsafe TLS configuration")
	}
	if err := loaded.Remove(ep); err != nil {
		t.Fatal(err)
	}
	if loaded.TLSCertificates()[ep] {
		t.Fatal("removed address still has a certificate")
	}
	if err := d.Remove(ep); err != nil {
		t.Fatal(err)
	}
}

func TestPathDialCertificateTargetsFinalAgent(t *testing.T) {
	crt := testAgentCRT(t)
	for _, endpoint := range []string{"wss://127.0.0.1:7777/jarpilot", "tls://via://jump/127.0.0.1:7777/jarpilot"} {
		if _, _, err := validateEndpointCertificate(endpoint, crt); err != nil {
			t.Fatalf("%s: %v", endpoint, err)
		}
	}
}

func TestDialCertificateValidation(t *testing.T) {
	crt := testAgentCRT(t)
	for _, tc := range []struct {
		name, endpoint string
		crt            []byte
	}{
		{"wrong host", "tls://wrong.invalid:7720", crt},
		{"private key", "tls://127.0.0.1:7720", []byte("-----BEGIN PRIVATE KEY-----\nAA==\n-----END PRIVATE KEY-----")},
		{"too large", "tls://127.0.0.1:7720", bytes.Repeat([]byte("a"), maxDialCertificateSize+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := validateEndpointCertificate(tc.endpoint, tc.crt); err == nil {
				t.Fatal("invalid certificate accepted")
			}
		})
	}
	d := NewDialer(nil, "", filepath.Join(t.TempDir(), "dial_agents.json"), nil)
	if err := d.AddWithCertificate("127.0.0.1:7720", crt); err == nil {
		t.Fatal("certificate accepted for a plain TCP address")
	}
}

func TestDialCertificateUploadPermissionAndUpdate(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	accounts, err := openAccounts(paths.UsersFile(), &Config{UIPassword: "initial-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"developer", "viewer"} {
		if err := accounts.create(role, role, "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := accounts.setNodeAccess(role, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub("token", paths.NodesFile())
	d := NewDialer(hub, "token", paths.DialAgents(), nil)
	h := newHandler(hub, &Config{Token: "token"}, paths, d, accounts)
	request := func(user, endpoint string, cert []byte) int {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("endpoint", endpoint); err != nil {
			t.Fatal(err)
		}
		part, err := form.CreateFormFile("file", "agent.crt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(part, bytes.NewReader(cert)); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/dial/cert", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.SetBasicAuth(user, "test-password-123")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	ep := "tls://127.0.0.1:1"
	if got := request("viewer", ep, testAgentCRT(t)); got != http.StatusForbidden {
		t.Fatalf("viewer upload status = %d", got)
	}
	if got := request("developer", ep, testAgentCRT(t)); got != http.StatusOK {
		t.Fatalf("developer upload status = %d", got)
	}
	if got := request("developer", ep, testAgentCRT(t)); got != http.StatusOK {
		t.Fatalf("developer update status = %d", got)
	}
	if got := request("developer", "legacy://"+ep, testAgentCRT(t)); got != http.StatusForbidden {
		t.Fatalf("developer legacy upload status = %d", got)
	}
	if !d.TLSCertificates()[ep] || !strings.Contains(strings.Join(d.List(), ","), ep) {
		t.Fatal("uploaded dial certificate missing")
	}
	if err := d.Remove(ep); err != nil {
		t.Fatal(err)
	}
}
