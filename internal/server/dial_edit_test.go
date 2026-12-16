package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

const dialEditCertMismatch = "原 CRT 证书与新目标地址不匹配，请上传新 CRT 证书或清除原证书"

// testAgentCRTFor issues a self-signed Agent certificate for the given IPs
// and DNS names, valid from notBefore to notAfter.
func testAgentCRTFor(t *testing.T, notBefore, notAfter time.Time, hosts ...string) []byte {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "agent"}, NotBefore: notBefore, NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true}
	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			cert.IPAddresses = append(cert.IPAddresses, ip)
		} else {
			cert.DNSNames = append(cert.DNSNames, host)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, privateKey.Public(), privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func validAgentCRT(t *testing.T, hosts ...string) []byte {
	t.Helper()
	return testAgentCRTFor(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), hosts...)
}

// newEditDialer returns a dialer with a hub, so that via:// addresses wait for
// their jump node instead of dialing, and removes every address at the end.
func newEditDialer(t *testing.T) (*Dialer, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "dial_agents.json")
	d := NewDialer(NewHub("token", filepath.Join(dir, "nodes.json")), "token", path, nil)
	t.Cleanup(func() { stopDialer(d) })
	return d, path
}

// editedEndpoint is Edit for the tests that only follow the saved address.
func editedEndpoint(d *Dialer, oldEp, newEp string, cert []byte, clearCert bool) (string, error) {
	saved, err := d.Edit(oldEp, newEp, cert, clearCert)
	return saved.Endpoint, err
}

func stopDialer(d *Dialer) {
	for _, ep := range d.List() {
		_ = d.Remove(ep)
	}
}

func dialStop(d *Dialer, ep string) chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.eps[ep]
}

func dialPinned(d *Dialer, ep string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tlsCerts[ep]
}

func stopped(stop chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func savedDialRecords(t *testing.T, path string) []dialRecord {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records []dialRecord
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatalf("saved dial addresses: %v: %s", err, data)
	}
	return records
}

func TestDialerEditMovesAddressAndKeepsReboot(t *testing.T) {
	d, path := newEditDialer(t)
	old := "127.0.0.1:1"
	if err := d.Add(old); err != nil {
		t.Fatal(err)
	}
	if err := d.SetRebootAllowed(old, true); err != nil {
		t.Fatal(err)
	}
	before := dialStop(d, old)
	next, err := editedEndpoint(d, " "+old+" ", " 127.0.0.1:2\n", nil, false)
	if err != nil || next != "127.0.0.1:2" {
		t.Fatalf("Edit = %q, %v", next, err)
	}
	if !reflect.DeepEqual(d.List(), []string{next}) {
		t.Fatalf("addresses after edit: %v", d.List())
	}
	if !d.AllowsReboot(next) || d.AllowsReboot(old) || len(d.RebootAllowed()) != 1 {
		t.Fatalf("reboot permission did not move with the address: %v", d.RebootAllowed())
	}
	if !stopped(before) {
		t.Fatal("the old connection was not stopped")
	}
	if after := dialStop(d, next); after == nil || after == before || stopped(after) {
		t.Fatal("the new address is not being dialed")
	}
	if records := savedDialRecords(t, path); len(records) != 1 || records[0].Endpoint != next || !records[0].AllowReboot || records[0].TLSCert != "" {
		t.Fatalf("saved records: %+v", records)
	}

	// A path, a jump node and a jump node with a path are all one edit away.
	for _, target := range []string{"127.0.0.1:7777/jarpilot", "via://jump/127.0.0.1:7720", "via://jump2/127.0.0.1:7777/jarpilot"} {
		previous := next
		if next, err = editedEndpoint(d, previous, target, nil, false); err != nil || next != target {
			t.Fatalf("Edit(%q -> %q) = %q, %v", previous, target, next, err)
		}
		if !reflect.DeepEqual(d.List(), []string{target}) || !d.AllowsReboot(target) {
			t.Fatalf("after %q: %v reboot=%v", target, d.List(), d.RebootAllowed())
		}
	}

	// Unknown and malformed addresses change nothing.
	current := dialStop(d, next)
	if _, err := d.Edit("127.0.0.1:9", "127.0.0.1:10", nil, false); !errors.Is(err, errDialEndpointMissing) {
		t.Fatalf("unknown address: %v", err)
	}
	if _, err := d.Edit("", "127.0.0.1:10", nil, false); !errors.Is(err, errDialEndpointMissing) {
		t.Fatalf("empty old address: %v", err)
	}
	for _, bad := range []string{"", "host-without-port", "127.0.0.1:70000", "tls://", "legacy://127.0.0.1:7777/jarpilot", "127.0.0.1:7777/../x"} {
		if _, err := d.Edit(next, bad, nil, false); err == nil || errors.Is(err, errDialEndpointMissing) {
			t.Fatalf("malformed address %q: %v", bad, err)
		}
	}
	if !reflect.DeepEqual(d.List(), []string{next}) || dialStop(d, next) != current || stopped(current) || !d.AllowsReboot(next) {
		t.Fatal("a refused edit changed the saved address or its connection")
	}

	// A restart reads the edited address and its reboot permission back.
	reloaded := NewDialer(NewHub("token", filepath.Join(t.TempDir(), "nodes.json")), "token", path, nil)
	defer stopDialer(reloaded)
	if !reflect.DeepEqual(reloaded.List(), []string{next}) || !reloaded.AllowsReboot(next) {
		t.Fatalf("reloaded: %v reboot=%v", reloaded.List(), reloaded.RebootAllowed())
	}
}

func TestDialerEditPinnedCertificate(t *testing.T) {
	d, path := newEditDialer(t)
	crt := validAgentCRT(t, "127.0.0.1", "agent.example")
	ep := "tls://127.0.0.1:1"
	if err := d.AddWithCertificate(ep, crt); err != nil {
		t.Fatal(err)
	}
	if err := d.SetRebootAllowed(ep, true); err != nil {
		t.Fatal(err)
	}
	pinned := dialPinned(d, ep)
	move := func(target string) {
		t.Helper()
		next, err := editedEndpoint(d, ep, target, nil, false)
		if err != nil || next != target {
			t.Fatalf("Edit(%q -> %q) = %q, %v", ep, target, next, err)
		}
		if got := dialPinned(d, target); got != pinned {
			t.Fatalf("%q did not keep the pinned certificate", target)
		}
		if len(d.TLSCertificates()) != 1 || !d.AllowsReboot(target) || !reflect.DeepEqual(d.List(), []string{target}) {
			t.Fatalf("after %q: %v certs=%v reboot=%v", target, d.List(), d.TLSCertificates(), d.RebootAllowed())
		}
		ep = target
	}
	// Same machine: another port, a path, a jump node, another name the
	// certificate also covers, and the wss:// spelling of TLS.
	move("tls://127.0.0.1:2")
	move("tls://127.0.0.1:7777/jarpilot")
	move("tls://via://jump/127.0.0.1:7777/jarpilot")
	move("tls://agent.example:7720")
	move("wss://agent.example:7777/jarpilot")
	move("via://jump/wss://127.0.0.1:7777/jarpilot")
	move("legacy://tls://127.0.0.1:7720")
	move("tls://127.0.0.1:1")
	// An unchanged address is saved and redialed.
	before := dialStop(d, ep)
	move(ep)
	if !stopped(before) || dialStop(d, ep) == before {
		t.Fatal("saving an unchanged address did not reconnect it")
	}

	// Another machine: the old certificate cannot follow.
	before = dialStop(d, ep)
	for _, target := range []string{"tls://10.9.9.9:7720", "tls://other.example:7720", "tls://via://jump/10.9.9.9:7777/jarpilot", "wss://other.example:7777/jarpilot"} {
		if _, err := d.Edit(ep, target, nil, false); err == nil || err.Error() != dialEditCertMismatch {
			t.Fatalf("Edit(%q -> %q) with the old certificate: %v", ep, target, err)
		}
	}
	// A certificate that is not the new machine's, a private key and a
	// certificate for a plain address are refused too.
	if _, err := d.Edit(ep, "tls://10.9.9.9:7720", crt, false); err == nil {
		t.Fatal("a certificate for another host was pinned")
	}
	if _, err := d.Edit(ep, ep, []byte("-----BEGIN PRIVATE KEY-----\nAA==\n-----END PRIVATE KEY-----"), false); err == nil {
		t.Fatal("a private key was pinned")
	}
	if _, err := d.Edit(ep, "127.0.0.1:1", crt, false); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("certificate accepted for a plain address: %v", err)
	}
	if dialStop(d, ep) != before || stopped(before) || dialPinned(d, ep) != pinned || !reflect.DeepEqual(d.List(), []string{ep}) || !d.AllowsReboot(ep) {
		t.Fatal("a refused edit disturbed the address, its certificate or its connection")
	}
	if records := savedDialRecords(t, path); len(records) != 1 || records[0].Endpoint != ep || records[0].TLSCert != pinned {
		t.Fatalf("a refused edit was saved: %+v", records)
	}

	// A new certificate moves the address to the other machine.
	other := validAgentCRT(t, "10.9.9.9")
	next, err := editedEndpoint(d, ep, "tls://10.9.9.9:7720", other, false)
	if err != nil || next != "tls://10.9.9.9:7720" {
		t.Fatalf("Edit with a new certificate = %q, %v", next, err)
	}
	ep = next
	cfg, err := d.endpointTLSConfig(ep)
	if err != nil {
		t.Fatal(err)
	}
	leaf := func(crt []byte) *x509.Certificate {
		block, _ := pem.Decode(crt)
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		return cert
	}
	if err := cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf(other)}}); err != nil {
		t.Fatalf("the new certificate is not the pinned one: %v", err)
	}
	if err := cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf(crt)}}); err == nil {
		t.Fatal("the replaced certificate is still accepted")
	}
	if !d.AllowsReboot(ep) || len(d.TLSCertificates()) != 1 {
		t.Fatal("replacing the certificate lost the reboot permission or left the old certificate")
	}
	// Replacing the certificate of an unchanged address reconnects it.
	replacement := validAgentCRT(t, "10.9.9.9")
	before = dialStop(d, ep)
	if _, err := d.Edit(ep, ep, replacement, false); err != nil {
		t.Fatal(err)
	}
	if dialPinned(d, ep) == "" || !stopped(before) || dialStop(d, ep) == before {
		t.Fatal("certificate replacement on the same address did not reconnect")
	}
	cfg, _ = d.endpointTLSConfig(ep)
	if err := cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf(replacement)}}); err != nil {
		t.Fatalf("replacement not pinned: %v", err)
	}

	// clear_cert drops the pinned certificate; so does turning TLS off.
	if next, err := editedEndpoint(d, ep, ep, nil, true); err != nil || next != ep || len(d.TLSCertificates()) != 0 || !d.AllowsReboot(ep) {
		t.Fatalf("clearing the certificate: %q %v certs=%v", next, err, d.TLSCertificates())
	}
	if records := savedDialRecords(t, path); len(records) != 1 || records[0].TLSCert != "" || !records[0].AllowReboot {
		t.Fatalf("cleared certificate still saved: %+v", records)
	}
	// With no certificate left the address moves freely.
	if next, err = editedEndpoint(d, ep, "tls://127.0.0.1:1", nil, false); err != nil {
		t.Fatal(err)
	}
	ep = next
	if _, err := d.Edit(ep, ep, crt, false); err != nil {
		t.Fatal(err)
	}
	if next, err = editedEndpoint(d, ep, "127.0.0.1:1", nil, false); err != nil || len(d.TLSCertificates()) != 0 || dialPinned(d, next) != "" {
		t.Fatalf("turning TLS off kept the certificate: %v certs=%v", err, d.TLSCertificates())
	}
	ep = next
	// clear_cert with a cross-host move needs no new certificate.
	if next, err = editedEndpoint(d, ep, "tls://127.0.0.1:1", crt, false); err != nil {
		t.Fatal(err)
	}
	ep = next
	if next, err = editedEndpoint(d, ep, "tls://10.9.9.9:7720", nil, true); err != nil || len(d.TLSCertificates()) != 0 {
		t.Fatalf("clearing while moving to another host: %v certs=%v", err, d.TLSCertificates())
	}
	ep = next

	// A restart reads the certificate and the reboot permission back.
	if next, err = editedEndpoint(d, ep, "tls://agent.example:7720", crt, false); err != nil {
		t.Fatal(err)
	}
	reloaded := NewDialer(NewHub("token", filepath.Join(t.TempDir(), "nodes.json")), "token", path, nil)
	defer stopDialer(reloaded)
	if !reflect.DeepEqual(reloaded.List(), []string{next}) || !reloaded.TLSCertificates()[next] || !reloaded.AllowsReboot(next) || dialPinned(reloaded, next) != dialPinned(d, next) {
		t.Fatalf("reloaded: %v certs=%v reboot=%v", reloaded.List(), reloaded.TLSCertificates(), reloaded.RebootAllowed())
	}
}

func TestDialerEditTLSModes(t *testing.T) {
	d, _ := newEditDialer(t)
	for ep, want := range map[string]bool{
		"127.0.0.1:1": false, "127.0.0.1:7777/jarpilot": false, "ws://127.0.0.1:7777/jarpilot": false, "via://jump/127.0.0.1:1": false,
		"legacy://127.0.0.1:1": false, "tls://127.0.0.1:1": true, "legacy://tls://via://jump/127.0.0.1:1": true,
		"wss://127.0.0.1:7777/jarpilot": true, "via://jump/wss://127.0.0.1:7777/jarpilot": true, "tls://ws://127.0.0.1:7777/jarpilot": true,
	} {
		if got := d.endpointUsesTLS(ep); got != want {
			t.Errorf("endpointUsesTLS(%q) = %v", ep, got)
		}
	}
	// An explicit wss:// address takes a pinned certificate when added, too.
	crt := validAgentCRT(t, "127.0.0.1")
	if err := d.AddWithCertificate("wss://127.0.0.1:7777/jarpilot", crt); err != nil {
		t.Fatalf("wss:// address refused a certificate: %v", err)
	}
	if err := d.AddWithCertificate("ws://127.0.0.1:7777/jarpilot", crt); err == nil {
		t.Fatal("ws:// address took a certificate")
	}

	// With dial_tls every address uses TLS: the certificate follows a plain one.
	dir := t.TempDir()
	all := newDialer(NewHub("token", filepath.Join(dir, "nodes.json")), "token", filepath.Join(dir, "dial_agents.json"), nil, &tls.Config{MinVersion: tls.VersionTLS12}, true)
	defer stopDialer(all)
	if err := all.AddWithCertificate("127.0.0.1:1", crt); err != nil {
		t.Fatal(err)
	}
	if next, err := editedEndpoint(all, "127.0.0.1:1", "127.0.0.1:2", nil, false); err != nil || !all.TLSCertificates()[next] {
		t.Fatalf("dial_tls edit: %v certs=%v", err, all.TLSCertificates())
	}
	if _, err := all.Edit("127.0.0.1:2", "10.9.9.9:2", nil, false); err == nil || err.Error() != dialEditCertMismatch {
		t.Fatalf("dial_tls edit to another host: %v", err)
	}
	if next, err := editedEndpoint(all, "127.0.0.1:2", "10.9.9.9:2", validAgentCRT(t, "10.9.9.9"), false); err != nil || !all.TLSCertificates()[next] {
		t.Fatalf("dial_tls edit with a new certificate: %v", err)
	}

	// An expired pinned certificate is reported as such, and stays until replaced or cleared.
	expired := string(testAgentCRTFor(t, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour), "127.0.0.1"))
	old := &Dialer{hub: d.hub, path: filepath.Join(t.TempDir(), "dial_agents.json"), eps: map[string]chan struct{}{"tls://127.0.0.1:1": make(chan struct{})},
		rebootAllowed: map[string]bool{}, tlsCerts: map[string]string{"tls://127.0.0.1:1": expired}}
	defer stopDialer(old)
	if _, err := old.Edit("tls://127.0.0.1:1", "tls://127.0.0.1:2", nil, false); err == nil || !strings.Contains(err.Error(), "已过期") {
		t.Fatalf("expired certificate: %v", err)
	}
	if dialPinned(old, "tls://127.0.0.1:1") != expired {
		t.Fatal("a refused edit dropped the expired certificate")
	}
	if next, err := editedEndpoint(old, "tls://127.0.0.1:1", "tls://127.0.0.1:2", nil, true); err != nil || len(old.TLSCertificates()) != 0 || next != "tls://127.0.0.1:2" {
		t.Fatalf("clearing an expired certificate: %v", err)
	}
}

func TestDialerEditConflictAndFailedSaveChangeNothing(t *testing.T) {
	d, path := newEditDialer(t)
	crt := validAgentCRT(t, "127.0.0.1")
	a, b := "tls://127.0.0.1:1", "127.0.0.1:2"
	if err := d.AddWithCertificate(a, crt); err != nil {
		t.Fatal(err)
	}
	if err := d.Add(b); err != nil {
		t.Fatal(err)
	}
	if err := d.SetRebootAllowed(a, true); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stopA, stopB, pinned := dialStop(d, a), dialStop(d, b), dialPinned(d, a)
	unchanged := func(when string) {
		t.Helper()
		if !reflect.DeepEqual(d.List(), []string{b, a}) || dialStop(d, a) != stopA || dialStop(d, b) != stopB || stopped(stopA) || stopped(stopB) {
			t.Fatalf("%s: addresses or connections changed: %v", when, d.List())
		}
		if dialPinned(d, a) != pinned || dialPinned(d, b) != "" || !d.AllowsReboot(a) || d.AllowsReboot(b) {
			t.Fatalf("%s: certificate or reboot permission changed", when)
		}
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, saved) {
			t.Fatalf("%s: saved file changed (%v)", when, err)
		}
	}
	// The target exists: with and without a certificate, in either direction.
	if _, err := d.Edit(a, b, nil, false); !errors.Is(err, errDialEndpointExists) {
		t.Fatalf("existing target: %v", err)
	}
	unchanged("existing target")
	if _, err := d.Edit(a, " "+b+" ", nil, true); !errors.Is(err, errDialEndpointExists) {
		t.Fatalf("existing target with clear_cert: %v", err)
	}
	if _, err := d.Edit(b, a, crt, false); !errors.Is(err, errDialEndpointExists) {
		t.Fatalf("existing target with a certificate: %v", err)
	}
	unchanged("existing target with a certificate")

	// The file cannot be written: memory is put back and the old connection kept.
	broken := &Dialer{path: filepath.Join(t.TempDir(), "missing", "dial_agents.json"), eps: map[string]chan struct{}{a: make(chan struct{}), b: make(chan struct{})},
		rebootAllowed: map[string]bool{a: true}, tlsCerts: map[string]string{a: pinned}}
	oldStop := dialStop(broken, a)
	for _, tc := range []struct {
		target string
		cert   []byte
		clear  bool
	}{{"tls://127.0.0.1:3", nil, false}, {"127.0.0.1:3", nil, false}, {a, nil, true}, {a, validAgentCRT(t, "127.0.0.1"), false}} {
		if _, err := broken.Edit(a, tc.target, tc.cert, tc.clear); err == nil {
			t.Fatalf("Edit(%q) saved to a missing directory", tc.target)
		}
		if !reflect.DeepEqual(broken.List(), []string{b, a}) || dialStop(broken, a) != oldStop || stopped(oldStop) {
			t.Fatalf("failed save to %q changed the addresses or stopped the connection: %v", tc.target, broken.List())
		}
		if dialPinned(broken, a) != pinned || len(broken.TLSCertificates()) != 1 || !broken.AllowsReboot(a) || len(broken.RebootAllowed()) != 1 {
			t.Fatalf("failed save to %q changed the certificate or reboot permission", tc.target)
		}
	}
}

func TestDialEditRoutePermissions(t *testing.T) {
	const path = "/api/dial/edit"
	if got := roleActionForRoute(http.MethodPost, path); got != "machine.remove" {
		t.Fatalf("action = %q", got)
	}
	for role, want := range map[string]bool{"admin": true, "manager": true, "operator": true, "developer": false, "viewer": false, "": false} {
		if got := roleMayMutate(role, http.MethodPost, path); got != want {
			t.Errorf("roleMayMutate(%q) = %v", role, got)
		}
	}
	if uploadRequest(httptest.NewRequest(http.MethodPost, path, nil)) || routeOpenToAll(http.MethodPost, path) || lookupRouteAdminOnly(path) {
		t.Fatal("the edit route is an upload route, open to all or admin only")
	}
	if reason := mcpForbidden(http.MethodPost, path, false); reason != "" {
		t.Fatalf("MCP tokens cannot edit dial addresses: %s", reason)
	}
}

type dialEditServer struct {
	t        *testing.T
	h        http.Handler
	hub      *Hub
	dialer   *Dialer
	accounts *accountStore
	sessions map[string]dialEditSession
}

type dialEditSession struct {
	cookie *http.Cookie
	csrf   string
}

const dialEditOrigin = "http://parent.example"

// newDialEditServer serves the given accounts (user -> role) next to the
// super administrator. "editor", "adder" and "rebooter" are custom roles on
// the viewer base holding only "移除机器与拨号", only "添加机器与拨号" and
// only "重启机器"; the account named "scoped" sees no machine until it is
// granted some.
func newDialEditServer(t *testing.T, users map[string]string, initial ...string) *dialEditServer {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]roleDefinition{
		"editor": {Base: "viewer", Menus: []string{"dashboard", "machines"}, Actions: []string{"machine.remove"}},
		"adder":  {Base: "viewer", Menus: []string{"dashboard", "machines"}, Actions: []string{"machine.add"}},
		// The same operations without the machines menu, and rebooting only.
		"editor-nomenu": {Base: "viewer", Menus: []string{"dashboard"}, Actions: []string{"machine.remove"}},
		"rebooter":      {Base: "viewer", Menus: []string{"dashboard", "machines"}, Actions: []string{"machine.reboot"}},
	} {
		role.ID, role.Name = id, id
		if err := accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
	}
	for user, role := range users {
		if err := accounts.create(user, role, rolesTestPassword); err != nil {
			t.Fatal(err)
		}
		if user != "scoped" {
			if err := accounts.setNodeAccess(user, true, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	hub := NewHub(cfg.Token, paths.NodesFile())
	dialer := NewDialer(hub, cfg.Token, paths.DialAgents(), initial)
	t.Cleanup(func() { stopDialer(dialer) })
	return &dialEditServer{t: t, h: newHandler(hub, cfg, paths, dialer, accounts), hub: hub, dialer: dialer, accounts: accounts, sessions: map[string]dialEditSession{}}
}

func (s *dialEditServer) password(user string) string {
	if user == "admin" {
		return "initial-admin-password"
	}
	return rolesTestPassword
}

// session signs the account in once, as the browser does; its requests then
// carry the session cookie and the CSRF token.
func (s *dialEditServer) session(user string) dialEditSession {
	s.t.Helper()
	if session, ok := s.sessions[user]; ok {
		return session
	}
	body, _ := json.Marshal(map[string]string{"username": user, "password": s.password(user)})
	r := httptest.NewRequest(http.MethodPost, dialEditOrigin+"/api/login", bytes.NewReader(body))
	r.Header.Set("Origin", dialEditOrigin)
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
		s.t.Fatalf("%s login: %d %s", user, w.Code, w.Body.String())
	}
	session := dialEditSession{cookie: w.Result().Cookies()[0]}
	r = httptest.NewRequest(http.MethodGet, dialEditOrigin+"/api/me", nil)
	r.AddCookie(session.cookie)
	w = httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	var me map[string]string
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &me) != nil || me["csrf"] == "" {
		s.t.Fatalf("%s identity: %d %s", user, w.Code, w.Body.String())
	}
	session.csrf = me["csrf"]
	s.sessions[user] = session
	return session
}

func (s *dialEditServer) request(user, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
	s.t.Helper()
	session := s.session(user)
	r := httptest.NewRequest(method, dialEditOrigin+path, bytes.NewReader(body))
	r.AddCookie(session.cookie)
	if method != http.MethodGet {
		r.Header.Set("Origin", dialEditOrigin)
		r.Header.Set("X-JarPilot-CSRF", session.csrf)
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w
}

func (s *dialEditServer) editJSON(user string, body any) *httptest.ResponseRecorder {
	s.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.request(user, http.MethodPost, "/api/dial/edit", "application/json", data)
}

func (s *dialEditServer) edit(user, old, next string) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.editJSON(user, map[string]any{"old_endpoint": old, "endpoint": next})
}

func (s *dialEditServer) editForm(user string, fields map[string]string, cert []byte) *httptest.ResponseRecorder {
	s.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := form.WriteField(name, value); err != nil {
			s.t.Fatal(err)
		}
	}
	if cert != nil {
		part, err := form.CreateFormFile("file", "agent.crt")
		if err != nil {
			s.t.Fatal(err)
		}
		if _, err := part.Write(cert); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		s.t.Fatal(err)
	}
	return s.request(user, http.MethodPost, "/api/dial/edit", form.FormDataContentType(), body.Bytes())
}

// audit returns the operation record as the super administrator reads it.
func (s *dialEditServer) audit() []AuditEntry {
	s.t.Helper()
	w := s.request("admin", http.MethodGet, "/api/audit?n=200", "", nil)
	var audit struct {
		Entries []AuditEntry `json:"entries"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &audit) != nil {
		s.t.Fatalf("audit: %d %s", w.Code, w.Body.String())
	}
	return audit.Entries
}

func dialEditError(w *httptest.ResponseRecorder) string {
	var out struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out.Error
}

func TestDialEditAPIRolesAndAddressChange(t *testing.T) {
	s := newDialEditServer(t, map[string]string{"mgr": "manager", "ops": "operator", "dev": "developer", "view": "viewer", "u-editor": "editor", "u-adder": "adder"}, "127.0.0.1:1", "127.0.0.1:5")
	if err := s.dialer.SetRebootAllowed("127.0.0.1:1", true); err != nil {
		t.Fatal(err)
	}
	// Whoever may only add machines, or only read, cannot change or
	// disconnect an existing address.
	for _, user := range []string{"dev", "view", "u-adder"} {
		if w := s.edit(user, "127.0.0.1:1", "127.0.0.1:2"); w.Code != http.StatusForbidden {
			t.Fatalf("%s edited a dial address: %d %s", user, w.Code, w.Body.String())
		}
		if w := s.editForm(user, map[string]string{"old_endpoint": "127.0.0.1:1", "endpoint": "127.0.0.1:2"}, nil); w.Code != http.StatusForbidden {
			t.Fatalf("%s edited a dial address with a form: %d", user, w.Code)
		}
	}
	if w := basicRequest(t, s.h, http.MethodPost, "/api/dial/edit", "ops", "wrong-password", []byte(`{}`)); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", w.Code)
	}
	if !reflect.DeepEqual(s.dialer.List(), []string{"127.0.0.1:1", "127.0.0.1:5"}) {
		t.Fatalf("a refused edit changed the addresses: %v", s.dialer.List())
	}
	// Operators, managers, the super administrator and a custom role given
	// "移除机器与拨号" edit in place.
	current := "127.0.0.1:1"
	for i, user := range []string{"ops", "mgr", "admin", "u-editor"} {
		next := "127.0.0.1:" + string(rune('6'+i))
		w := s.edit(user, " "+current+" ", next+"\n")
		var out map[string]string
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out["result"] != "ok" || out["endpoint"] != next {
			t.Fatalf("%s edit: %d %s", user, w.Code, w.Body.String())
		}
		if !reflect.DeepEqual(s.dialer.List(), []string{"127.0.0.1:5", next}) || !s.dialer.AllowsReboot(next) || s.dialer.AllowsReboot(current) {
			t.Fatalf("after %s: %v reboot=%v", user, s.dialer.List(), s.dialer.RebootAllowed())
		}
		current = next
	}

	for _, tc := range []struct {
		name      string
		old, next string
		code      int
		message   string
	}{
		{"unknown address", "127.0.0.1:99", "127.0.0.1:98", http.StatusNotFound, "拨号地址不存在"},
		{"empty old address", "", "127.0.0.1:98", http.StatusNotFound, "拨号地址不存在"},
		{"malformed old address", "nonsense", "127.0.0.1:98", http.StatusNotFound, "拨号地址不存在"},
		{"empty new address", current, "", http.StatusBadRequest, "地址格式"},
		{"malformed new address", current, "127.0.0.1", http.StatusBadRequest, "地址格式"},
		{"query in a path address", current, "ws://127.0.0.1:7777/jarpilot?token=x", http.StatusBadRequest, "地址格式"},
		{"existing target", current, "127.0.0.1:5", http.StatusConflict, "目标拨号地址已存在"},
	} {
		w := s.edit("ops", tc.old, tc.next)
		if w.Code != tc.code || !strings.Contains(dialEditError(w), tc.message) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	if w := s.request("ops", http.MethodPost, "/api/dial/edit", "application/json", []byte(`not json`)); w.Code != http.StatusBadRequest {
		t.Fatalf("malformed body: %d", w.Code)
	}
	if w := s.request("ops", http.MethodGet, "/api/dial/edit", "", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", w.Code)
	}
	if w := s.request("admin", http.MethodPut, "/api/dial/edit", "application/json", []byte(`{}`)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT: %d", w.Code)
	}
	// The API also takes Basic Auth, as scripts use it.
	if w := basicRequest(t, s.h, http.MethodPost, "/api/dial/edit", "ops", rolesTestPassword, []byte(`{"old_endpoint":"127.0.0.1:99","endpoint":"127.0.0.1:98"}`)); w.Code != http.StatusNotFound {
		t.Fatalf("Basic Auth edit of an unknown address: %d %s", w.Code, w.Body.String())
	}
	// A browser request without the CSRF token is refused.
	forged := httptest.NewRequest(http.MethodPost, dialEditOrigin+"/api/dial/edit", strings.NewReader(`{"old_endpoint":"`+current+`","endpoint":"127.0.0.1:97"}`))
	forged.Header.Set("Content-Type", "application/json")
	forged.Header.Set("Origin", dialEditOrigin)
	forged.AddCookie(s.session("ops").cookie)
	forgedResult := httptest.NewRecorder()
	s.h.ServeHTTP(forgedResult, forged)
	if forgedResult.Code != http.StatusForbidden {
		t.Fatalf("edit without the CSRF token: %d", forgedResult.Code)
	}
	if !reflect.DeepEqual(s.dialer.List(), []string{"127.0.0.1:5", current}) || !s.dialer.AllowsReboot(current) {
		t.Fatalf("refused edits changed the addresses: %v", s.dialer.List())
	}

	// The operation record says what changed, for the super administrator.
	results := map[string]int{}
	refused := 0
	for _, entry := range s.audit() {
		if entry.Path != "/api/dial/edit" {
			continue
		}
		if entry.Status == http.StatusOK {
			results[entry.Result] = entry.Status
		} else if entry.Result != "" {
			t.Errorf("a refused edit was recorded with a result: %+v", entry)
		} else if entry.Status == http.StatusForbidden {
			refused++
		}
	}
	for _, want := range []string{"127.0.0.1:1 -> 127.0.0.1:6", "127.0.0.1:6 -> 127.0.0.1:7", "127.0.0.1:7 -> 127.0.0.1:8", "127.0.0.1:8 -> 127.0.0.1:9"} {
		if results[want] != http.StatusOK {
			t.Errorf("operation record lacks %q: %v", want, results)
		}
	}
	if refused < 6 {
		t.Errorf("refused edits recorded: %d", refused)
	}
}

func TestDialEditAPICertificate(t *testing.T) {
	s := newDialEditServer(t, map[string]string{"ops": "operator"})
	crt := validAgentCRT(t, "127.0.0.1", "agent.example")
	ep := "tls://127.0.0.1:1"
	if err := s.dialer.AddWithCertificate(ep, crt); err != nil {
		t.Fatal(err)
	}
	if err := s.dialer.SetRebootAllowed(ep, true); err != nil {
		t.Fatal(err)
	}
	pinned := dialPinned(s.dialer, ep)
	ok := func(w *httptest.ResponseRecorder, want string) {
		t.Helper()
		var out map[string]string
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out["endpoint"] != want {
			t.Fatalf("edit to %q: %d %s", want, w.Code, w.Body.String())
		}
		if !reflect.DeepEqual(s.dialer.List(), []string{want}) || !s.dialer.AllowsReboot(want) {
			t.Fatalf("after %q: %v reboot=%v", want, s.dialer.List(), s.dialer.RebootAllowed())
		}
		ep = want
	}
	// Same host: the certificate is kept, by JSON and by a form without a file.
	ok(s.edit("ops", ep, "tls://127.0.0.1:2"), "tls://127.0.0.1:2")
	ok(s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": "tls://agent.example:7777/jarpilot"}, nil), "tls://agent.example:7777/jarpilot")
	if dialPinned(s.dialer, ep) != pinned {
		t.Fatal("same-host edits did not keep the pinned certificate")
	}
	// Another host without a new certificate: refused with the reason, nothing changed.
	before := dialStop(s.dialer, ep)
	for _, w := range []*httptest.ResponseRecorder{
		s.edit("ops", ep, "tls://10.9.9.9:7720"),
		s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": "tls://10.9.9.9:7720"}, nil),
		s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": "tls://10.9.9.9:7720", "clear_cert": "0"}, nil),
	} {
		if w.Code != http.StatusBadRequest || dialEditError(w) != dialEditCertMismatch {
			t.Fatalf("cross-host edit with the old certificate: %d %s", w.Code, w.Body.String())
		}
	}
	// A certificate of another machine, an empty file and an oversized file are refused.
	if w := s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": "tls://10.9.9.9:7720"}, crt); w.Code != http.StatusBadRequest {
		t.Fatalf("wrong certificate: %d %s", w.Code, w.Body.String())
	}
	if w := s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": ep}, []byte{}); w.Code != http.StatusBadRequest {
		t.Fatalf("empty certificate: %d %s", w.Code, w.Body.String())
	}
	if w := s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": ep}, bytes.Repeat([]byte("a"), maxDialCertificateSize+1)); w.Code != http.StatusBadRequest {
		t.Fatalf("oversized certificate: %d", w.Code)
	}
	if w := s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": "127.0.0.1:1"}, crt); w.Code != http.StatusBadRequest || !strings.Contains(dialEditError(w), "TLS") {
		t.Fatalf("certificate for a plain address: %d %s", w.Code, w.Body.String())
	}
	if dialStop(s.dialer, ep) != before || stopped(before) || dialPinned(s.dialer, ep) != pinned || !reflect.DeepEqual(s.dialer.List(), []string{ep}) {
		t.Fatal("refused certificate edits disturbed the address")
	}
	// A new certificate moves it to the other host.
	other := validAgentCRT(t, "10.9.9.9")
	ok(s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": "tls://10.9.9.9:7720"}, other), "tls://10.9.9.9:7720")
	if got := dialPinned(s.dialer, ep); got == "" || got == pinned || len(s.dialer.TLSCertificates()) != 1 {
		t.Fatal("the uploaded certificate was not pinned to the new address")
	}
	// clear_cert: by form, then (after pinning again) by JSON while moving hosts.
	ok(s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": ep, "clear_cert": "1"}, nil), ep)
	if len(s.dialer.TLSCertificates()) != 0 {
		t.Fatal("clear_cert in a form kept the certificate")
	}
	ok(s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": ep}, other), ep)
	ok(s.editJSON("ops", map[string]any{"old_endpoint": ep, "endpoint": "tls://127.0.0.1:1", "clear_cert": true}), "tls://127.0.0.1:1")
	if len(s.dialer.TLSCertificates()) != 0 {
		t.Fatal("clear_cert in JSON kept the certificate")
	}
	// Turning TLS off drops the certificate without being asked.
	ok(s.editForm("ops", map[string]string{"old_endpoint": ep, "endpoint": ep}, crt), ep)
	ok(s.edit("ops", ep, "127.0.0.1:1"), "127.0.0.1:1")
	if len(s.dialer.TLSCertificates()) != 0 {
		t.Fatal("a plain address kept a pinned certificate")
	}

	// What happened to the certificate is in the operation record.
	recorded := map[string]bool{}
	for _, entry := range s.audit() {
		if entry.Path == "/api/dial/edit" && entry.Status == http.StatusOK {
			recorded[entry.Result] = true
		}
		if entry.Path == "/api/dial/edit" && strings.Contains(string(entry.Request)+entry.Result, "BEGIN CERTIFICATE") {
			t.Fatalf("a certificate was written to the operation record: %+v", entry)
		}
	}
	for _, want := range []string{
		"tls://127.0.0.1:1 -> tls://127.0.0.1:2；保留原 CRT",
		"tls://127.0.0.1:2 -> tls://agent.example:7777/jarpilot；保留原 CRT",
		"tls://agent.example:7777/jarpilot -> tls://10.9.9.9:7720；已上传新 CRT",
		"tls://10.9.9.9:7720 -> tls://10.9.9.9:7720；已清除原 CRT",
		// The first CRT of an address that had none is an upload, not a kept one.
		"tls://10.9.9.9:7720 -> tls://10.9.9.9:7720；已上传新 CRT",
		"tls://10.9.9.9:7720 -> tls://127.0.0.1:1；已清除原 CRT",
		"tls://127.0.0.1:1 -> tls://127.0.0.1:1；已上传新 CRT",
		"tls://127.0.0.1:1 -> 127.0.0.1:1；已清除原 CRT",
	} {
		if !recorded[want] {
			t.Errorf("operation record lacks %q: %v", want, recorded)
		}
	}
	// With no CRT before or after, the record says nothing about one.
	ok(s.edit("ops", ep, "tls://127.0.0.1:3"), "tls://127.0.0.1:3")
	ok(s.editJSON("ops", map[string]any{"old_endpoint": ep, "endpoint": "127.0.0.1:3", "clear_cert": true}), "127.0.0.1:3")
	for _, entry := range s.audit() {
		if entry.Path == "/api/dial/edit" && entry.Status == http.StatusOK {
			recorded[entry.Result] = true
		}
	}
	for _, want := range []string{"127.0.0.1:1 -> tls://127.0.0.1:3", "tls://127.0.0.1:3 -> 127.0.0.1:3"} {
		if !recorded[want] {
			t.Errorf("operation record lacks %q: %v", want, recorded)
		}
	}
	if len(recorded) != 10 {
		t.Errorf("operation record has other results: %v", recorded)
	}
}

func TestDialEditAPILegacyIsForTheSuperAdministrator(t *testing.T) {
	s := newDialEditServer(t, map[string]string{"mgr": "manager", "ops": "operator", "u-editor": "editor"}, "127.0.0.1:1", "legacy://127.0.0.1:2")
	want := []string{"127.0.0.1:1", "legacy://127.0.0.1:2"}
	for _, user := range []string{"mgr", "ops", "u-editor"} {
		for _, tc := range []struct{ name, old, next string }{
			{"turn the old handshake on", "127.0.0.1:1", "legacy://127.0.0.1:1"},
			{"turn it on with spaces", "127.0.0.1:1", "  legacy://127.0.0.1:1"},
			{"turn it on with TLS", "127.0.0.1:1", "legacy://tls://127.0.0.1:1"},
			{"point a legacy address elsewhere", "legacy://127.0.0.1:2", "legacy://10.9.9.9:2"},
			{"point a legacy address elsewhere without the prefix", "legacy://127.0.0.1:2", "10.9.9.9:2"},
			{"malformed legacy target", "127.0.0.1:1", "legacy://127.0.0.1:7777/jarpilot"},
			{"unknown legacy address", "legacy://127.0.0.1:9", "127.0.0.1:9"},
		} {
			if w := s.edit(user, tc.old, tc.next); w.Code != http.StatusForbidden {
				t.Errorf("%s: %s: %d %s", user, tc.name, w.Code, w.Body.String())
			}
			if w := s.editForm(user, map[string]string{"old_endpoint": tc.old, "endpoint": tc.next}, nil); w.Code != http.StatusForbidden {
				t.Errorf("%s: %s by form: %d %s", user, tc.name, w.Code, w.Body.String())
			}
		}
	}
	if !reflect.DeepEqual(s.dialer.List(), want) {
		t.Fatalf("a refused legacy edit changed the addresses: %v", s.dialer.List())
	}
	// The super administrator may: change a legacy address, drop the prefix, put it back.
	for _, step := range [][2]string{
		{"legacy://127.0.0.1:2", "legacy://127.0.0.1:3"},
		{"legacy://127.0.0.1:3", "127.0.0.1:7777/jarpilot"},
		{"127.0.0.1:7777/jarpilot", "legacy://127.0.0.1:2"},
	} {
		if w := s.edit("admin", step[0], step[1]); w.Code != http.StatusOK {
			t.Fatalf("admin %q -> %q: %d %s", step[0], step[1], w.Code, w.Body.String())
		}
	}
	if w := s.edit("admin", "legacy://127.0.0.1:2", "legacy://127.0.0.1:7777/jarpilot"); w.Code != http.StatusBadRequest {
		t.Fatalf("legacy WebSocket address: %d %s", w.Code, w.Body.String())
	}
	if !reflect.DeepEqual(s.dialer.List(), want) {
		t.Fatalf("after the super administrator's edits: %v", s.dialer.List())
	}
}

func TestDialEditAPIScopedAccount(t *testing.T) {
	own, hidden, loose := "127.0.0.1:1", "127.0.0.1:2", "127.0.0.1:3"
	s := newDialEditServer(t, map[string]string{"scoped": "operator", "ops": "operator"}, own, hidden, loose)
	// "scoped" is an operator that sees machine a only; machine b and the
	// unattached address belong to others.
	s.hub.mu.Lock()
	s.hub.nodes["a"] = &nodeEntry{info: proto.NodeInfo{ID: "a", Name: "mine"}, conn: &agentConn{dialEndpoint: own}}
	s.hub.nodes["b"] = &nodeEntry{info: proto.NodeInfo{ID: "b", Name: "theirs"}, conn: &agentConn{dialEndpoint: hidden}}
	s.hub.mu.Unlock()
	if w := s.request("admin", http.MethodPut, "/api/users/scoped/nodes", "application/json", []byte(`{"all_nodes":false,"node_ids":["a"]}`)); w.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", w.Code, w.Body.String())
	}
	var listed struct {
		Endpoints []string `json:"endpoints"`
	}
	if w := s.request("scoped", http.MethodGet, "/api/dial", "", nil); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &listed) != nil || !reflect.DeepEqual(listed.Endpoints, []string{own}) {
		t.Fatalf("scoped list: %d %s", w.Code, w.Body.String())
	}
	all := []string{own, hidden, loose}
	// Addresses of other machines answer exactly as unknown ones do.
	unknown := s.edit("scoped", "127.0.0.1:99", "127.0.0.1:98")
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown address: %d", unknown.Code)
	}
	for _, old := range []string{hidden, loose, " " + hidden + " "} {
		for _, next := range []string{"127.0.0.1:98", own, "nonsense"} {
			w := s.edit("scoped", old, next)
			if w.Code != unknown.Code || w.Body.String() != unknown.Body.String() {
				t.Fatalf("hidden %q -> %q: %d %s, unknown answers %d %s", old, next, w.Code, w.Body.String(), unknown.Code, unknown.Body.String())
			}
		}
		if w := s.editForm("scoped", map[string]string{"old_endpoint": old, "endpoint": "127.0.0.1:98", "clear_cert": "1"}, nil); w.Code != http.StatusNotFound {
			t.Fatalf("hidden %q by form: %d", old, w.Code)
		}
	}
	// Its own address cannot be moved onto one of theirs, and the answer does
	// not say that the address is taken.
	for _, target := range []string{hidden, loose, " " + hidden} {
		w := s.edit("scoped", own, target)
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "已存在") || strings.Contains(w.Body.String(), strings.TrimSpace(target)) {
			t.Fatalf("own -> hidden %q: %d %s", target, w.Code, w.Body.String())
		}
	}
	if !reflect.DeepEqual(s.dialer.List(), all) {
		t.Fatalf("a refused scoped edit changed the addresses: %v", s.dialer.List())
	}
	// A scoped operator still cannot touch the old handshake.
	if w := s.edit("scoped", own, "legacy://"+own); w.Code != http.StatusForbidden {
		t.Fatalf("scoped legacy: %d", w.Code)
	}
	// Its own address moves to a free one.
	if w := s.edit("scoped", own, "127.0.0.1:4"); w.Code != http.StatusOK {
		t.Fatalf("scoped own edit: %d %s", w.Code, w.Body.String())
	}
	if !reflect.DeepEqual(s.dialer.List(), []string{hidden, loose, "127.0.0.1:4"}) {
		t.Fatalf("after the scoped edit: %v", s.dialer.List())
	}
	// An account that sees every machine is told when the target is taken.
	if w := s.edit("ops", hidden, loose); w.Code != http.StatusConflict {
		t.Fatalf("unscoped existing target: %d %s", w.Code, w.Body.String())
	}
}

func TestDialEditAPISurvivesRestart(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "admin", Token: "token"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	dialer := NewDialer(hub, cfg.Token, paths.DialAgents(), nil)
	defer stopDialer(dialer)
	crt := validAgentCRT(t, "127.0.0.1")
	if err := dialer.AddWithCertificate("tls://127.0.0.1:1", crt); err != nil {
		t.Fatal(err)
	}
	if err := dialer.SetRebootAllowed("tls://127.0.0.1:1", true); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(hub, cfg, paths, dialer)
	if w := basicRequest(t, h, http.MethodPost, "/api/dial/edit", "admin", "admin", []byte(`{"old_endpoint":"tls://127.0.0.1:1","endpoint":"tls://via://jump/127.0.0.1:7777/jarpilot"}`)); w.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", w.Code, w.Body.String())
	}
	const next = "tls://via://jump/127.0.0.1:7777/jarpilot"
	restarted := NewDialer(NewHub(cfg.Token, paths.NodesFile()), cfg.Token, paths.DialAgents(), nil)
	defer stopDialer(restarted)
	if !reflect.DeepEqual(restarted.List(), []string{next}) || !restarted.AllowsReboot(next) || !restarted.TLSCertificates()[next] || dialPinned(restarted, next) != dialPinned(dialer, next) {
		t.Fatalf("after restart: %v reboot=%v certs=%v", restarted.List(), restarted.RebootAllowed(), restarted.TLSCertificates())
	}
	var listed struct {
		Endpoints []string        `json:"endpoints"`
		Reboot    map[string]bool `json:"reboot_allowed"`
		Certs     map[string]bool `json:"tls_certificates"`
	}
	if w := basicRequest(t, h, http.MethodGet, "/api/dial", "admin", "admin", nil); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &listed) != nil ||
		!reflect.DeepEqual(listed.Endpoints, []string{next}) || !listed.Reboot[next] || !listed.Certs[next] {
		t.Fatalf("list after edit: %d %s", w.Code, w.Body.String())
	}
}

// The saved address and what became of the pinned CRT come from Edit itself,
// decided under its lock: the operation record is written from them alone.
func TestDialerEditReportsCertificateChange(t *testing.T) {
	d, _ := newEditDialer(t)
	crt := validAgentCRT(t, "127.0.0.1")
	ep := "127.0.0.1:1"
	if err := d.Add(ep); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name   string
		target string
		cert   []byte
		clear  bool
		want   dialCertChange
		note   string
	}{
		{"a plain address has no CRT", "127.0.0.1:2", nil, false, dialCertUnpinned, ""},
		{"clear_cert with nothing pinned", " 127.0.0.1:2 ", nil, true, dialCertUnpinned, ""},
		{"TLS without a CRT", "tls://127.0.0.1:2", nil, false, dialCertUnpinned, ""},
		{"the first CRT", "tls://127.0.0.1:2", crt, false, dialCertUploaded, "；已上传新 CRT"},
		{"the pinned CRT follows the address", "tls://127.0.0.1:3", nil, false, dialCertKept, "；保留原 CRT"},
		{"saved unchanged", "tls://127.0.0.1:3", nil, false, dialCertKept, "；保留原 CRT"},
		{"a new CRT replaces the pinned one", "tls://127.0.0.1:3", validAgentCRT(t, "127.0.0.1"), false, dialCertUploaded, "；已上传新 CRT"},
		{"a new CRT comes before clear_cert", "tls://127.0.0.1:4", crt, true, dialCertUploaded, "；已上传新 CRT"},
		{"clear_cert drops it", "tls://127.0.0.1:4", nil, true, dialCertCleared, "；已清除原 CRT"},
		{"nothing left to clear", "tls://127.0.0.1:4", nil, true, dialCertUnpinned, ""},
		{"pinned again", "wss://127.0.0.1:7777/jarpilot", crt, false, dialCertUploaded, "；已上传新 CRT"},
		{"turning TLS off drops it", "127.0.0.1:7777/jarpilot", nil, false, dialCertCleared, "；已清除原 CRT"},
	} {
		target := strings.TrimSpace(step.target)
		saved, err := d.Edit(ep, step.target, step.cert, step.clear)
		if err != nil || saved != (dialEditResult{Endpoint: target, Cert: step.want}) {
			t.Fatalf("%s: Edit(%q -> %q) = %+v, %v", step.name, ep, step.target, saved, err)
		}
		if pinned := dialPinned(d, target) != ""; pinned != (step.want == dialCertKept || step.want == dialCertUploaded) {
			t.Fatalf("%s: reported %d while pinned = %v", step.name, saved.Cert, pinned)
		}
		if got, want := dialEditSummary(ep, saved), ep+" -> "+target+step.note; got != want {
			t.Fatalf("%s: operation record %q, want %q", step.name, got, want)
		}
		ep = target
	}
	// A refused edit reports no address and no certificate change.
	if err := d.AddWithCertificate("tls://127.0.0.1:9", crt); err != nil {
		t.Fatal(err)
	}
	for name, refused := range map[string]func() (dialEditResult, error){
		"unknown address":     func() (dialEditResult, error) { return d.Edit("127.0.0.1:99", "127.0.0.1:98", crt, true) },
		"malformed address":   func() (dialEditResult, error) { return d.Edit(ep, "nonsense", nil, true) },
		"existing target":     func() (dialEditResult, error) { return d.Edit("tls://127.0.0.1:9", ep, nil, true) },
		"CRT of another host": func() (dialEditResult, error) { return d.Edit("tls://127.0.0.1:9", "tls://10.9.9.9:9", crt, false) },
		"CRT cannot follow":   func() (dialEditResult, error) { return d.Edit("tls://127.0.0.1:9", "tls://10.9.9.9:9", nil, false) },
		"CRT without TLS":     func() (dialEditResult, error) { return d.Edit("tls://127.0.0.1:9", "127.0.0.1:9", crt, false) },
	} {
		if saved, err := refused(); err == nil || saved != (dialEditResult{}) {
			t.Errorf("%s: Edit = %+v, %v", name, saved, err)
		}
	}
	if !reflect.DeepEqual(d.List(), []string{ep, "tls://127.0.0.1:9"}) || dialPinned(d, "tls://127.0.0.1:9") == "" {
		t.Fatalf("refused edits changed the addresses: %v certs=%v", d.List(), d.TLSCertificates())
	}
}

// The JSON form carries two addresses and a flag: it is cut off at 8 KiB,
// before anything is changed. The CRT upload form keeps its own limit.
func TestDialEditAPIJSONBodyLimit(t *testing.T) {
	s := newDialEditServer(t, map[string]string{"ops": "operator"}, "127.0.0.1:1")
	padded := func(old, next string, size int) []byte {
		body := map[string]string{"old_endpoint": old, "endpoint": next, "note": ""}
		empty, _ := json.Marshal(body)
		body["note"] = strings.Repeat("a", size-len(empty))
		data, err := json.Marshal(body)
		if err != nil || len(data) != size {
			t.Fatalf("padded body: %d bytes, %v", len(data), err)
		}
		return data
	}
	for _, size := range []int{maxDialEditJSONSize + 1, 4 * maxDialEditJSONSize, 1 << 20} {
		for _, contentType := range []string{"application/json", "", "text/plain"} {
			w := s.request("ops", http.MethodPost, "/api/dial/edit", contentType, padded("127.0.0.1:1", "127.0.0.1:2", size))
			if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(dialEditError(w), "8 KiB") {
				t.Fatalf("%d-byte %q body: %d %s", size, contentType, w.Code, w.Body.String())
			}
		}
	}
	if !reflect.DeepEqual(s.dialer.List(), []string{"127.0.0.1:1"}) {
		t.Fatalf("an oversized edit changed the addresses: %v", s.dialer.List())
	}
	// Exactly at the limit it is read and applied, as any smaller body is.
	if w := s.request("ops", http.MethodPost, "/api/dial/edit", "application/json", padded("127.0.0.1:1", "127.0.0.1:2", maxDialEditJSONSize)); w.Code != http.StatusOK {
		t.Fatalf("body at the limit: %d %s", w.Code, w.Body.String())
	}
	// The form with a CRT is bound by the certificate limit, not by this one.
	form := map[string]string{"old_endpoint": "127.0.0.1:2", "endpoint": "127.0.0.1:3", "note": strings.Repeat("a", 2*maxDialEditJSONSize)}
	if w := s.editForm("ops", form, nil); w.Code != http.StatusOK {
		t.Fatalf("form larger than the JSON limit: %d %s", w.Code, w.Body.String())
	}
	if !reflect.DeepEqual(s.dialer.List(), []string{"127.0.0.1:3"}) {
		t.Fatalf("after the edits: %v", s.dialer.List())
	}
	// The refused bodies changed nothing and left no result in the operation record.
	refused := 0
	for _, entry := range s.audit() {
		if entry.Path == "/api/dial/edit" && entry.Status == http.StatusRequestEntityTooLarge {
			refused++
			if entry.Result != "" {
				t.Errorf("an oversized edit was recorded with a result: %+v", entry)
			}
		}
	}
	if refused != 9 {
		t.Errorf("oversized edits recorded: %d", refused)
	}
}

// An address another request takes between the check and the save answers a
// scoped account exactly as one that was taken all along: unavailable, never
// "已存在" for an address it may not see.
func TestDialEditAPITakenTargetIsHiddenFromScopedAccount(t *testing.T) {
	const own, mine, hidden = "tls://127.0.0.1:1", "127.0.0.1:2", "tls://10.9.9.9:7720"
	s := newDialEditServer(t, map[string]string{"scoped": "operator", "ops": "operator"}, mine)
	if err := s.dialer.AddWithCertificate(own, validAgentCRT(t, "127.0.0.1")); err != nil {
		t.Fatal(err)
	}
	s.hub.mu.Lock()
	s.hub.nodes["a"] = &nodeEntry{info: proto.NodeInfo{ID: "a", Name: "mine"}, conn: &agentConn{dialEndpoint: own}}
	s.hub.nodes["c"] = &nodeEntry{info: proto.NodeInfo{ID: "c", Name: "mine too"}, conn: &agentConn{dialEndpoint: mine}}
	s.hub.mu.Unlock()
	if err := s.accounts.setNodeAccess("scoped", false, []string{"a", "c"}); err != nil {
		t.Fatal(err)
	}
	api := &apiServer{hub: s.hub, dialer: s.dialer, accounts: s.accounts}
	scoped := principal{Username: "scoped", Role: "operator", RoleID: "operator"}
	const unavailable = "新拨号地址不可用"
	_, missing := s.dialer.Edit("127.0.0.1:99", hidden, nil, false)
	if !errors.Is(missing, errDialEndpointMissing) {
		t.Fatalf("unknown address: %v", missing)
	}
	for _, tc := range []struct {
		name    string
		who     principal
		target  string
		err     error
		code    int
		message string
	}{
		{"scoped, target taken by others", scoped, hidden, errDialEndpointExists, http.StatusNotFound, unavailable},
		{"scoped, target taken by others, spaced", scoped, " " + hidden + " ", errDialEndpointExists, http.StatusNotFound, unavailable},
		{"scoped, target is its own other address", scoped, mine, errDialEndpointExists, http.StatusConflict, errDialEndpointExists.Error()},
		{"sees every machine", principal{Username: "ops", Role: "operator", RoleID: "operator"}, hidden, errDialEndpointExists, http.StatusConflict, errDialEndpointExists.Error()},
		{"super administrator", principal{Username: "admin", Role: "admin", RoleID: "admin"}, hidden, errDialEndpointExists, http.StatusConflict, errDialEndpointExists.Error()},
		{"old address gone", scoped, hidden, missing, http.StatusNotFound, "拨号地址不存在"},
		{"any other refusal", scoped, hidden, errors.New(dialEditCertMismatch), http.StatusBadRequest, dialEditCertMismatch},
	} {
		if code, err := api.dialEditFailure(tc.who, tc.target, tc.err); code != tc.code || err == nil || err.Error() != tc.message {
			t.Errorf("%s: %d %v, want %d %s", tc.name, code, err, tc.code, tc.message)
		}
	}

	// Over HTTP. While the hidden address is saved the check before the save
	// refuses it; while it is free the pinned CRT cannot follow to another
	// host, so nothing is ever saved.
	present := func(saved bool) {
		s.dialer.mu.Lock()
		if saved {
			s.dialer.eps[hidden] = make(chan struct{})
		} else {
			delete(s.dialer.eps, hidden)
		}
		s.dialer.mu.Unlock()
	}
	defer present(false)
	if w := s.edit("scoped", own, hidden); w.Code != http.StatusBadRequest || dialEditError(w) != dialEditCertMismatch {
		t.Fatalf("free target: %d %s", w.Code, w.Body.String())
	}
	present(true)
	taken := s.edit("scoped", own, hidden)
	if taken.Code != http.StatusNotFound || dialEditError(taken) != unavailable {
		t.Fatalf("taken target: %d %s", taken.Code, taken.Body.String())
	}
	if w := s.edit("ops", own, hidden); w.Code != http.StatusConflict {
		t.Fatalf("an account that sees every machine: %d %s", w.Code, w.Body.String())
	}
	if w := s.edit("scoped", own, mine); w.Code != http.StatusConflict {
		t.Fatalf("scoped account moving onto its own other address: %d %s", w.Code, w.Body.String())
	}
	// The address comes and goes while the scoped account keeps trying: every
	// answer is one of the two above, whenever the other request lands.
	stop, flickering := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(flickering)
		for saved := false; ; saved = !saved {
			select {
			case <-stop:
				return
			default:
			}
			present(saved)
			runtime.Gosched()
		}
	}()
	answers := map[int]int{}
	for i := 0; i < 300; i++ {
		w := s.edit("scoped", own, hidden)
		answers[w.Code]++
		if !(w.Code == http.StatusNotFound && w.Body.String() == taken.Body.String()) && !(w.Code == http.StatusBadRequest && dialEditError(w) == dialEditCertMismatch) {
			close(stop)
			<-flickering
			t.Fatalf("attempt %d while the target comes and goes: %d %s", i, w.Code, w.Body.String())
		}
	}
	close(stop)
	<-flickering
	present(false)
	t.Logf("answers while the target came and went: %v", answers)
	if !reflect.DeepEqual(s.dialer.List(), []string{mine, own}) || dialPinned(s.dialer, own) == "" {
		t.Fatalf("refused edits changed the addresses: %v", s.dialer.List())
	}
}

// What the server allows the roles that cannot add machines: the page shows
// them the dial card with exactly these actions (canSeeDialCard in dial.js).
func TestDialAPIForRolesWithoutAddingMachines(t *testing.T) {
	const first, second = "127.0.0.1:1", "tls://127.0.0.1:2"
	s := newDialEditServer(t, map[string]string{"u-editor": "editor", "u-adder": "adder", "u-rebooter": "rebooter", "u-nomenu": "editor-nomenu", "view": "viewer"}, first, second)
	post := func(user, path, body string) int {
		t.Helper()
		return s.request(user, http.MethodPost, path, "application/json", []byte(body)).Code
	}
	certForm := func(user string) int {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("endpoint", second)
		part, _ := form.CreateFormFile("file", "agent.crt")
		_, _ = part.Write(validAgentCRT(t, "127.0.0.1"))
		_ = form.Close()
		return s.request(user, http.MethodPost, "/api/dial/cert", form.FormDataContentType(), body.Bytes()).Code
	}
	// Everyone with the machines menu reads the list; without it nobody does.
	for user, want := range map[string]int{"u-editor": http.StatusOK, "u-adder": http.StatusOK, "u-rebooter": http.StatusOK, "view": http.StatusOK, "u-nomenu": http.StatusForbidden} {
		w := s.request(user, http.MethodGet, "/api/dial", "", nil)
		var listed struct {
			Endpoints []string `json:"endpoints"`
		}
		if w.Code != want || (want == http.StatusOK && (json.Unmarshal(w.Body.Bytes(), &listed) != nil || !reflect.DeepEqual(listed.Endpoints, []string{first, second}))) {
			t.Errorf("%s list: %d %s", user, w.Code, w.Body.String())
		}
	}
	// Only "移除机器与拨号": no adding, no CRT update, no reconnect, no reboot switch.
	for _, user := range []string{"u-editor", "u-rebooter", "view"} {
		if code := post(user, "/api/dial", `{"endpoint":"127.0.0.1:9"}`); code != http.StatusForbidden {
			t.Errorf("%s added a dial address: %d", user, code)
		}
		if code := certForm(user); code != http.StatusForbidden {
			t.Errorf("%s updated a CRT: %d", user, code)
		}
		if code := post(user, "/api/dial/reconnect", `{"endpoint":"`+first+`"}`); code != http.StatusForbidden {
			t.Errorf("%s reconnected a dial address: %d", user, code)
		}
	}
	for _, user := range []string{"u-editor", "u-adder", "view"} {
		if code := post(user, "/api/dial/reboot", `{"endpoint":"`+first+`","allowed":true}`); code != http.StatusForbidden {
			t.Errorf("%s changed the reboot switch: %d", user, code)
		}
	}
	for _, user := range []string{"u-adder", "u-rebooter", "view"} {
		if code := post(user, "/api/dial/edit", `{"old_endpoint":"`+first+`","endpoint":"127.0.0.1:8"}`); code != http.StatusForbidden {
			t.Errorf("%s edited a dial address: %d", user, code)
		}
		if code := post(user, "/api/dial/remove", `{"endpoint":"`+first+`"}`); code != http.StatusForbidden {
			t.Errorf("%s removed a dial address: %d", user, code)
		}
	}
	if !reflect.DeepEqual(s.dialer.List(), []string{first, second}) || len(s.dialer.RebootAllowed()) != 0 || len(s.dialer.TLSCertificates()) != 0 {
		t.Fatalf("refused requests changed the addresses: %v", s.dialer.List())
	}
	// Each role does what it was given.
	if code := post("u-rebooter", "/api/dial/reboot", `{"endpoint":"`+first+`","allowed":true}`); code != http.StatusOK || !s.dialer.AllowsReboot(first) {
		t.Errorf("rebooter reboot switch: %d", code)
	}
	if code := post("u-adder", "/api/dial/reconnect", `{"endpoint":"`+first+`"}`); code != http.StatusOK {
		t.Errorf("adder reconnect: %d", code)
	}
	if code := certForm("u-adder"); code != http.StatusOK || !s.dialer.TLSCertificates()[second] {
		t.Errorf("adder CRT update: %d", code)
	}
	if code := post("u-editor", "/api/dial/edit", `{"old_endpoint":"`+first+`","endpoint":"127.0.0.1:8"}`); code != http.StatusOK || !s.dialer.AllowsReboot("127.0.0.1:8") {
		t.Errorf("editor edit: %d", code)
	}
	if code := post("u-editor", "/api/dial/remove", `{"endpoint":"`+second+`"}`); code != http.StatusOK {
		t.Errorf("editor remove: %d", code)
	}
	if !reflect.DeepEqual(s.dialer.List(), []string{"127.0.0.1:8"}) {
		t.Fatalf("after the allowed requests: %v", s.dialer.List())
	}
}
