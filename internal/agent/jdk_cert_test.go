package agent

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func testJdkCertPair(t *testing.T) ([]byte, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test.local"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}, &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test.local"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func testJdkCertificateDownload(t *testing.T, data []byte) (proto.JdkCertImportPayload, fileDownloader) {
	t.Helper()
	p := proto.JdkCertImportPayload{FileID: "test", Size: int64(len(data)), Name: "jdk17", Alias: "test-cert", TransferID: "test"}
	return p, func(_, dst, _ string, _ int64, _ string) error { return os.WriteFile(dst, data, 0o600) }
}

func TestJdkTrustImportBacksUpOriginal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell keytool fixture")
	}
	c := testConnector(t, nil)
	root := filepath.Join(c.paths.JDKDir(), "jdk17")
	store := filepath.Join(root, "lib", "security", "cacerts")
	if err := os.MkdirAll(filepath.Dir(store), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nread password\n[ \"$password\" = 'changeit' ] || exit 7\nfor last; do :; done\nprintf imported >> \"$last\"\n"
	if err := os.WriteFile(filepath.Join(root, "bin", "keytool"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	cert, _ := testJdkCertPair(t)
	p, download := testJdkCertificateDownload(t, cert)
	out, err := c.JdkCertImport(p, download)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := os.ReadFile(store)
	backup, _ := os.ReadFile(out["backup"].(string))
	if string(current) != "originalimported" || string(backup) != "original" {
		t.Fatalf("store %q backup %q", current, backup)
	}
	records, err := readJdkCertRecords(root)
	if err != nil || len(records) != 1 || records[0].Alias != "test-cert" || len(records[0].SHA256) != 64 {
		t.Fatalf("saved certificate records: %+v, %v", records, err)
	}
	list, err := c.JdkList()
	if err != nil || len(list) != 1 || len(list[0].ImportedCerts) != 1 {
		t.Fatalf("JDK list certificates: %+v, %v", list, err)
	}
	_, key := testJdkCertPair(t)
	if err := validJdkCertificate(append(cert, key...)); err == nil {
		t.Fatal("CRT containing a private key accepted")
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "keytool"), []byte("#!/bin/sh\nexit 9\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.JdkCertImport(p, download); err == nil {
		t.Fatal("failed keytool accepted")
	}
	afterFailure, _ := os.ReadFile(store)
	if string(afterFailure) != string(current) {
		t.Fatal("failed import changed existing trust store")
	}
	list, err = c.JdkList()
	if err != nil || len(list[0].ImportedCerts) != 1 {
		t.Fatalf("failed import changed records: %+v, %v", list, err)
	}
	if _, err := c.JdkCertImport(proto.JdkCertImportPayload{Name: "../outside", Alias: "test-cert", Size: 1}, download); err == nil {
		t.Fatal("path traversal accepted")
	}
	if _, err := c.JdkCertImport(proto.JdkCertImportPayload{Name: "jdk17", Alias: "bad alias", Size: 1}, download); err == nil {
		t.Fatal("invalid alias accepted")
	}
	if _, err := jdkTrustStore(filepath.Join(c.paths.JDKDir(), "missing")); err == nil || !strings.Contains(err.Error(), "cacerts") {
		t.Fatalf("missing trust store: %v", err)
	}
}
