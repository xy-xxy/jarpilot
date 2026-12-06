package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// testCert makes a certificate for 127.0.0.1 signed by parent (self-signed
// when parent is nil), with its PKCS#8 key.
func testCert(t *testing.T, parent *x509.Certificate, parentKey *ecdsa.PrivateKey, isCA bool, notBefore, notAfter time.Time) (*x509.Certificate, *ecdsa.PrivateKey, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "jarpilot-test"},
		NotBefore: notBefore, NotAfter: notAfter, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		BasicConstraintsValid: isCA, IsCA: isCA}
	if parent == nil {
		parent, parentKey = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

// testServerPair makes a self-signed certificate for 127.0.0.1 and its key.
func testServerPair(t *testing.T, notBefore, notAfter time.Time) (certPEM, keyPEM []byte) {
	t.Helper()
	_, _, certPEM, keyPEM = testCert(t, nil, nil, false, notBefore, notAfter)
	return certPEM, keyPEM
}

func writeTestFiles(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFindCertsPair(t *testing.T) {
	for _, tc := range []struct {
		name          string
		files         []string
		dirs          []string
		cert, key     string
		ignored       string
		errorContains []string
	}{
		{name: "empty folder means HTTP"},
		{name: "other files and hidden ones are not certificates", files: []string{"README.txt", ".old.crt", ".old.key", "chain.pem"}, dirs: []string{"backup.crt"}},
		{name: "one of each", files: []string{"jarpilot.example.com.crt", "private.key"}, cert: "jarpilot.example.com.crt", key: "private.key"},
		{name: "extension case does not matter", files: []string{"SERVER.CRT", "server.KEY"}, cert: "SERVER.CRT", key: "server.KEY"},
		{name: "files that are not certificates or keys", files: []string{"a.crt", "b.crt", "c.key"}, errorContains: []string{"对不上", "a.crt、b.crt"}},
		{name: "certificate without key", files: []string{"server.crt"}, errorContains: []string{"server.crt", "没有私钥"}},
		{name: "key with a .pem certificate", files: []string{"server.key", "server.pem"}, errorContains: []string{"server.key", "没有证书", ".pem"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "certs")
			files := map[string][]byte{}
			for _, name := range tc.files {
				files[name] = []byte("x")
			}
			writeTestFiles(t, dir, files)
			for _, name := range tc.dirs {
				if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cert, key, ignored, err := findCertsPair(dir)
			if len(tc.errorContains) > 0 {
				if err == nil {
					t.Fatalf("no error; got %q %q", cert, key)
				}
				for _, part := range tc.errorContains {
					if !strings.Contains(err.Error(), part) {
						t.Fatalf("error %q lacks %q", err, part)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := func(name string) string {
				if name == "" {
					return ""
				}
				return filepath.Join(dir, name)
			}
			if cert != want(tc.cert) || key != want(tc.key) || strings.Join(ignored, ",") != tc.ignored {
				t.Fatalf("got %q %q ignored %v", cert, key, ignored)
			}
		})
	}
	if cert, key, _, err := findCertsPair(filepath.Join(t.TempDir(), "missing")); cert != "" || key != "" || err != nil {
		t.Fatalf("missing folder: %q %q %v", cert, key, err)
	}
}

func TestFindCertsPairMatchesByContent(t *testing.T) {
	now := time.Now()
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	ca, caKey, caPEM, caKeyPEM := testCert(t, nil, nil, true, from, until)
	_, _, serverPEM, serverKeyPEM := testCert(t, ca, caKey, false, from, until)
	_, _, otherPEM, otherKeyPEM := testCert(t, ca, caKey, false, from, until)
	_, _, selfCAPEM, selfCAKeyPEM := testCert(t, nil, nil, true, from, until)
	_, _, lonePEM, _ := testCert(t, nil, nil, false, from, until)
	for _, tc := range []struct {
		name          string
		files         map[string][]byte
		cert, key     string
		ignored       string
		errorContains []string
	}{
		{name: "a CA kept beside the certificate it signed",
			files: map[string][]byte{"ca.crt": caPEM, "ca.key": caKeyPEM, "203.0.113.7.crt": serverPEM, "203.0.113.7.key": serverKeyPEM, "203.0.113.7.csr": []byte("request")},
			cert:  "203.0.113.7.crt", key: "203.0.113.7.key", ignored: "ca.crt,ca.key"},
		{name: "names that do not match", files: map[string][]byte{"site.crt": serverPEM, "private.key": serverKeyPEM, "chain.crt": caPEM},
			cert: "site.crt", key: "private.key", ignored: "chain.crt"},
		{name: "two certificates, the one sharing a name wins", files: map[string][]byte{"a.crt": serverPEM, "a.key": serverKeyPEM, "b.crt": otherPEM, "x.key": otherKeyPEM},
			cert: "a.crt", key: "a.key", ignored: "b.crt,x.key"},
		{name: "two certificates named apart", files: map[string][]byte{"a.crt": serverPEM, "x.key": serverKeyPEM, "b.crt": otherPEM, "y.key": otherKeyPEM},
			errorContains: []string{"2 对", "a.crt 和 x.key", "b.crt 和 y.key", "分不清"}},
		{name: "a self-signed CA certificate alone is used", files: map[string][]byte{"server.crt": selfCAPEM, "server.key": selfCAKeyPEM, "chain.crt": caPEM},
			cert: "server.crt", key: "server.key", ignored: "chain.crt"},
		{name: "no key fits", files: map[string][]byte{"a.crt": serverPEM, "b.crt": lonePEM, "other.key": otherKeyPEM},
			errorContains: []string{"对不上", "a.crt、b.crt", "other.key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "certs")
			writeTestFiles(t, dir, tc.files)
			cert, key, ignored, err := findCertsPair(dir)
			if len(tc.errorContains) > 0 {
				if err == nil {
					t.Fatalf("no error; got %q %q", cert, key)
				}
				for _, part := range tc.errorContains {
					if !strings.Contains(err.Error(), part) {
						t.Fatalf("error %q lacks %q", err, part)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cert != filepath.Join(dir, tc.cert) || key != filepath.Join(dir, tc.key) || strings.Join(ignored, ",") != tc.ignored {
				t.Fatalf("got %q %q ignored %v", cert, key, ignored)
			}
			if _, err := loadServerCertificate(cert, key); err != nil {
				t.Fatalf("chosen pair does not load: %v", err)
			}
		})
	}
}

func TestLoadServerCertificateExplainsCommonMistakes(t *testing.T) {
	now := time.Now()
	certPEM, keyPEM := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	_, otherKey := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	block, _ := pem.Decode(certPEM)
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string][]byte{
		"good.crt": certPEM, "good.key": keyPEM, "other.key": otherKey,
		"der.crt":       block.Bytes,
		"pkcs8enc.key":  pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte("sealed")}),
		"legacyenc.key": pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-256-CBC,00"}, Bytes: []byte("sealed")}),
		"notes.key":     []byte("not a key"),
	})
	path := func(name string) string { return filepath.Join(dir, name) }
	if pair, err := loadServerCertificate(path("good.crt"), path("good.key")); err != nil || len(pair.Certificate) != 1 {
		t.Fatalf("good pair: %v", err)
	}
	for _, tc := range []struct{ name, cert, key, want string }{
		{"swapped files", "good.key", "good.crt", "放反"},
		{"certificate given as key", "good.crt", "good.crt", "放反"},
		{"binary certificate", "der.crt", "good.key", "openssl x509 -inform der"},
		{"key of another certificate", "good.crt", "other.key", "不是一对"},
		{"key with a password", "good.crt", "pkcs8enc.key", "设了密码"},
		{"older key with a password", "good.crt", "legacyenc.key", "openssl pkey"},
		{"text that is not a key", "good.crt", "notes.key", "不是 PEM 格式"},
		{"missing certificate", "gone.crt", "good.key", "读取证书"},
	} {
		if _, err := loadServerCertificate(path(tc.cert), path(tc.key)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestCertificateWarningForBrowsersRefusingIt(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name             string
		notBefore, after time.Time
		want             string
	}{
		{"valid", now.Add(-time.Hour), now.Add(time.Hour), ""},
		{"expired", now.Add(-48 * time.Hour), now.Add(-time.Hour), "过期"},
		{"not yet valid", now.Add(time.Hour), now.Add(48 * time.Hour), "才生效"},
	} {
		certPEM, keyPEM := testServerPair(t, tc.notBefore, tc.after)
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			t.Fatal(err)
		}
		got := certificateWarning(pair, "server.crt", now)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
}

func TestEnsureDirsCreatesPrivateCertsFolder(t *testing.T) {
	paths := NewPaths(filepath.Join(t.TempDir(), "data"))
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(paths.CertsDir())
	if err != nil || !info.IsDir() {
		t.Fatalf("certs folder: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("certs folder holds private keys but is %v", info.Mode().Perm())
	}
}

// startTestProgram runs a Program on a free local port and returns its address.
func startTestProgram(t *testing.T, p *Program) string {
	t.Helper()
	previousLog := log.Writer()
	t.Cleanup(func() {
		log.SetOutput(previousLog)
		if p.logFile != nil {
			p.logFile.Close()
		}
	})
	if err := p.setup(); err != nil {
		t.Fatal(err)
	}
	ln, err := p.listen()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.httpSrv.Serve(ln) }()
	t.Cleanup(func() {
		_ = p.httpSrv.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	return ln.Addr().String()
}

func TestCertsFolderServesHTTPSAndKeepsHTTPOnOnePort(t *testing.T) {
	p := NewProgram(t.TempDir())
	now := time.Now()
	certPEM, keyPEM := testServerPair(t, now.Add(-time.Hour), now.Add(30*24*time.Hour))
	writeTestFiles(t, p.paths.Base, map[string][]byte{"server.yaml": []byte("listen_addr: 127.0.0.1:0\n")})
	writeTestFiles(t, p.paths.CertsDir(), map[string][]byte{"server.crt": certPEM, "server.key": keyPEM})
	addr := startTestProgram(t, p)

	if cert, _ := p.cfg.tlsFiles(); cert != filepath.Join(p.paths.CertsDir(), "server.crt") {
		t.Fatalf("certificate in use: %q", cert)
	}
	if saved, err := os.ReadFile(p.paths.Config()); err != nil || strings.Contains(string(saved), "tls_") {
		t.Fatalf("the certs folder leaked into server.yaml: %s %v", saved, err)
	}
	if h, ok := p.httpSrv.Handler.(*handlerWithConsoles); !ok || h.consoles.api.tlsExpires.IsZero() {
		t.Fatal("certificate expiry is not shown")
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	secure := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	plain := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(client *http.Client, url string, header map[string]string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", url, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}

	// A client that connects and says nothing must not hold up others.
	silent, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()

	started := time.Now()
	if resp := get(secure, "https://"+addr+"/login", nil); resp.StatusCode != http.StatusOK || resp.TLS == nil {
		t.Fatalf("HTTPS login page: %d", resp.StatusCode)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("a silent client held up HTTPS")
	}
	if resp := get(secure, "https://"+addr+"/api/crypto/key", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTPS API: %d", resp.StatusCode)
	}
	for _, path := range []string{"/", "/login", "/login?next=%2F"} {
		resp := get(plain, "http://"+addr+path, map[string]string{"Accept": "text/html"})
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "https://"+addr+path {
			t.Fatalf("HTTP %s: %d %q", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	// Agents, parent Servers and scripts set up before HTTPS keep working.
	if resp := get(plain, "http://"+addr+"/api/crypto/key", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("plain HTTP API: %d", resp.StatusCode)
	}
	if resp := get(plain, "http://"+addr+"/ws/agent", nil); resp.StatusCode == http.StatusFound {
		t.Fatal("plain Agent connection was redirected")
	}
	if resp := get(plain, "http://"+addr+"/", map[string]string{"X-Forwarded-Proto": "https"}); strings.HasPrefix(resp.Header.Get("Location"), "https://") {
		t.Fatal("a page already served over HTTPS by a proxy was redirected again, which loops")
	}
}

func TestServerYAMLCertificateWinsOverCertsFolder(t *testing.T) {
	p := NewProgram(t.TempDir())
	now := time.Now()
	certPEM, keyPEM := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	other, otherKey := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	own := filepath.Join(p.paths.Base, "own")
	writeTestFiles(t, own, map[string][]byte{"a.crt": certPEM, "a.key": keyPEM})
	writeTestFiles(t, p.paths.CertsDir(), map[string][]byte{"b.crt": other, "b.key": otherKey})
	yaml := "listen_addr: 127.0.0.1:0\ntls_cert_file: " + filepath.Join(own, "a.crt") + "\ntls_key_file: " + filepath.Join(own, "a.key") + "\n"
	writeTestFiles(t, p.paths.Base, map[string][]byte{"server.yaml": []byte(yaml)})
	startTestProgram(t, p)
	if cert, key := p.cfg.tlsFiles(); cert != filepath.Join(own, "a.crt") || key != filepath.Join(own, "a.key") {
		t.Fatalf("in use: %q %q", cert, key)
	}

	// A half-filled certs folder does not matter while server.yaml names the pair.
	q := NewProgram(t.TempDir())
	writeTestFiles(t, q.paths.CertsDir(), map[string][]byte{"lonely.crt": other})
	writeTestFiles(t, q.paths.Base, map[string][]byte{"server.yaml": []byte(yaml)})
	startTestProgram(t, q)
}

func TestBrokenCertsFolderKeepsHTTPAndSaysWhy(t *testing.T) {
	now := time.Now()
	certPEM, _ := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	_, otherKey := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	for _, tc := range []struct {
		name  string
		files map[string][]byte
		want  string
	}{
		{"certificate without key", map[string][]byte{"server.crt": certPEM}, "没有私钥"},
		{"pair that does not belong together", map[string][]byte{"server.crt": certPEM, "server.key": otherKey}, "不是一对"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram(t.TempDir())
			writeTestFiles(t, p.paths.Base, map[string][]byte{"server.yaml": []byte("listen_addr: 127.0.0.1:0\nui_password: broken-certs-password-123\n")})
			writeTestFiles(t, p.paths.CertsDir(), tc.files)
			addr := startTestProgram(t, p)
			if p.tlsCert != nil || p.cfg.tlsEnabled() || !strings.Contains(p.tlsError, tc.want) {
				t.Fatalf("tls %v enabled %v error %q", p.tlsCert != nil, p.cfg.tlsEnabled(), p.tlsError)
			}
			client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := client.Get("http://" + addr + "/login")
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("plain HTTP login page: %v %v", resp, err)
			}
			resp.Body.Close()
			req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/server/info", nil)
			req.SetBasicAuth("admin", "broken-certs-password-123")
			resp, err = client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if !strings.Contains(string(body), `"tls_error"`) || !strings.Contains(string(body), tc.want) {
				t.Fatalf("home page is not told why HTTPS is off: %d %s", resp.StatusCode, body)
			}
			logged, _ := os.ReadFile(p.paths.ServerLog())
			if !strings.Contains(string(logged), "控制端按 HTTP 运行") || !strings.Contains(string(logged), tc.want) {
				t.Fatalf("server.log does not say why: %s", logged)
			}
		})
	}
}

func TestBrokenServerYAMLCertificateStopsTheStart(t *testing.T) {
	now := time.Now()
	certPEM, _ := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	_, otherKey := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	p := NewProgram(t.TempDir())
	own := filepath.Join(p.paths.Base, "own")
	writeTestFiles(t, own, map[string][]byte{"a.crt": certPEM, "a.key": otherKey})
	writeTestFiles(t, p.paths.Base, map[string][]byte{"server.yaml": []byte("listen_addr: 127.0.0.1:0\ntls_cert_file: " + filepath.Join(own, "a.crt") + "\ntls_key_file: " + filepath.Join(own, "a.key") + "\n")})
	previousLog := log.Writer()
	defer log.SetOutput(previousLog)
	err := p.setup()
	if p.logFile != nil {
		p.logFile.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "不是一对") {
		t.Fatalf("a certificate named in server.yaml must work: %v", err)
	}
}

func TestStartFailureLoggedForUpgradeRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	before := "2026/12/04 10:00:00 控制端启动失败: 旧的失败\n"
	writeTestFiles(t, filepath.Dir(path), map[string][]byte{"server.log": []byte(before)})
	offset := fileSize(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("2026/12/04 10:01:00 jarpilot-server 启动\n2026/12/04 10:01:00 控制端启动失败: 无法启用 HTTPS：私钥 a.key 设了密码\n")
	f.Close()
	if got := startFailureLogged(path, offset); got != "无法启用 HTTPS：私钥 a.key 设了密码" {
		t.Fatalf("got %q", got)
	}
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("2026/12/04 10:02:00 HTTP 服务启动失败: listen tcp 0.0.0.0:7700: bind: address already in use\n" + strings.Repeat("长", 10) + "\n")
	f.Close()
	if got := startFailureLogged(path, offset); !strings.HasPrefix(got, "HTTP 服务启动失败: listen tcp") {
		t.Fatalf("listen failure: %q", got)
	}
	if got := startFailureLogged(path, fileSize(path)); got != "" {
		t.Fatalf("an earlier failure was blamed on the new Server: %q", got)
	}
	if got := startFailureLogged(path, fileSize(path)+100); !strings.HasPrefix(got, "HTTP 服务启动失败") {
		t.Fatalf("a log cleared meanwhile is read from its start: %q", got)
	}
	if got := startFailureLogged(filepath.Join(t.TempDir(), "missing.log"), 0); got != "" {
		t.Fatalf("missing log: %q", got)
	}
	long := filepath.Join(t.TempDir(), "long.log")
	writeTestFiles(t, filepath.Dir(long), map[string][]byte{"long.log": []byte("控制端启动失败: " + strings.Repeat("长", 800) + "\n")})
	if got := []rune(startFailureLogged(long, 0)); len(got) != 501 {
		t.Fatalf("long reason not cut: %d", len(got))
	}
}

func TestRedirectToHTTPSOnlyMovesPages(t *testing.T) {
	a := &apiServer{cfg: &Config{BasePath: "/jp", certsCert: "server.crt", certsKey: "server.key"}}
	for _, tc := range []struct {
		method, target string
		tls            bool
		want           string
	}{
		{"GET", "http://10.0.0.5:7700/jp", false, "https://10.0.0.5:7700/jp"},
		{"GET", "http://10.0.0.5:7700/jp/", false, "https://10.0.0.5:7700/jp/"},
		{"HEAD", "http://10.0.0.5:7700/jp/login?x=1", false, "https://10.0.0.5:7700/jp/login?x=1"},
		{"GET", "http://10.0.0.5:7700/", false, "https://10.0.0.5:7700/"},
		{"GET", "http://10.0.0.5:7700/jp/api/nodes", false, ""},
		{"GET", "http://10.0.0.5:7700/jp/ws/agent", false, ""},
		{"GET", "http://10.0.0.5:7700/jp/assets/app/core.js", false, ""},
		{"POST", "http://10.0.0.5:7700/jp/login", false, ""},
		{"GET", "https://10.0.0.5:7700/jp/login", true, ""},
	} {
		r := httptest.NewRequest(tc.method, tc.target, nil)
		if !tc.tls {
			r.TLS = nil
		}
		w := httptest.NewRecorder()
		moved := a.redirectToHTTPS(w, r)
		if got := w.Header().Get("Location"); moved != (tc.want != "") || got != tc.want {
			t.Errorf("%s %s: moved=%v location %q, want %q", tc.method, tc.target, moved, got, tc.want)
		}
	}
	a.cfg = &Config{}
	if a.redirectToHTTPS(httptest.NewRecorder(), httptest.NewRequest("GET", "http://10.0.0.5:7700/", nil)) {
		t.Fatal("redirected without a certificate")
	}
}

// A middleware or machine web page reached over plain HTTP under its own name
// answers with absolute redirects; they must stay on the page port the
// browser opened, with its scheme.
func TestKeepRedirectInProxy(t *testing.T) {
	for _, tc := range []struct {
		name, browser, forwarded, location, want string
		https                                    bool
	}{
		{"middleware names the page port over http", "192.168.2.2:17800", "192.168.2.2:17800", "http://192.168.2.2:17800/console/", "https://192.168.2.2:17800/console/", true},
		{"query and fragment kept", "192.168.2.2:17800", "192.168.2.2:17800", "http://192.168.2.2:17800/nacos/?a=1#/login", "https://192.168.2.2:17800/nacos/?a=1#/login", true},
		{"machine web page names itself", "192.168.2.2:17801", "10.0.0.5:8080", "http://10.0.0.5:8080/app/", "https://192.168.2.2:17801/app/", true},
		{"machine web page on port 80 without a port", "192.168.2.2:17801", "10.0.0.5:80", "http://10.0.0.5/app/", "https://192.168.2.2:17801/app/", true},
		{"child Server's address through a relay", "192.168.2.2:17863", "child.example:7700", "http://child.example:7700/ui/", "https://192.168.2.2:17863/ui/", true},
		{"HTTPS child Server on default port 443", "192.168.2.2:17863", "https://child.example", "https://child.example/ui/", "https://192.168.2.2:17863/ui/", true},
		{"HTTPS child Server on default port 443 opened over plain HTTP", "192.168.2.2:17863", "https://child.example", "https://child.example/ui/?x=1", "http://192.168.2.2:17863/ui/?x=1", false},
		{"plain HTTP port 80 upstream does not rewrite port 443 redirect", "192.168.2.2:17801", "http://10.0.0.5", "https://10.0.0.5/other", "https://10.0.0.5/other", true},
		{"plain HTTP keeps http, but stays on the page port", "192.168.2.2:17801", "10.0.0.5:8080", "http://10.0.0.5:8080/app/", "http://192.168.2.2:17801/app/", false},
		{"already right", "192.168.2.2:17800", "192.168.2.2:17800", "https://192.168.2.2:17800/x", "https://192.168.2.2:17800/x", true},
		{"relative redirect untouched", "192.168.2.2:17800", "192.168.2.2:17800", "/console/", "/console/", true},
		{"another site untouched", "192.168.2.2:17800", "192.168.2.2:17800", "http://login.example.com/sso", "http://login.example.com/sso", true},
		{"another port of the same machine untouched", "192.168.2.2:17800", "10.0.0.5:8080", "http://10.0.0.5:9090/x", "http://10.0.0.5:9090/x", true},
		{"not a web address", "192.168.2.2:17800", "192.168.2.2:17800", "ftp://192.168.2.2:17800/x", "ftp://192.168.2.2:17800/x", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// As a machine web page port sees it: HTTPS, but r.TLS unset.
			in := httptest.NewRequest(http.MethodGet, "http://"+tc.browser+"/", nil)
			marked := withBrowserOrigin(in, tc.https)
			out := marked.Clone(marked.Context())
			if strings.HasPrefix(tc.forwarded, "http://") || strings.HasPrefix(tc.forwarded, "https://") {
				fwd, err := url.Parse(tc.forwarded)
				if err != nil {
					t.Fatal(err)
				}
				out.URL.Scheme = fwd.Scheme
				out.URL.Host = fwd.Host
				out.Host = fwd.Host
			} else {
				out.Host = tc.forwarded
			}
			resp := &http.Response{Request: out, Header: http.Header{"Location": {tc.location}}}
			if err := keepRedirectInProxy(resp); err != nil {
				t.Fatal(err)
			}
			if got := resp.Header.Get("Location"); got != tc.want {
				t.Fatalf("Location %q, want %q", got, tc.want)
			}
		})
	}
	// Responses of requests that did not come through a page port, and
	// responses without a redirect, are left alone.
	resp := &http.Response{Request: httptest.NewRequest(http.MethodGet, "http://x/", nil), Header: http.Header{"Location": {"http://x/y"}}}
	if keepRedirectInProxy(resp); resp.Header.Get("Location") != "http://x/y" {
		t.Fatal("rewrote a redirect without a browser origin")
	}
}

// A machine web page port counts its connections by wrapping them. With
// HTTPS on, the HTTP server must still see TLS, or pages behind it look like
// plain HTTP and their own form posts and WebSockets are refused as
// cross-site; and a closed connection must be reported as the one counted.
func TestMachineWebPortKeepsTLSVisibleAndCountsConnections(t *testing.T) {
	now := time.Now()
	certPEM, keyPEM := testServerPair(t, now.Add(-time.Hour), now.Add(time.Hour))
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	counted := make(chan net.Conn, 4)
	closed := make(chan net.Conn, 4)
	listener := &portalTrackedListener{Listener: raw, tlsConfig: &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12},
		onClose: func(conn net.Conn) { closed <- conn }}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.TLS != nil && requestOriginAllowed(r, nil) {
				_, _ = io.WriteString(w, "https, same site")
			}
		}),
		ConnState: func(conn net.Conn, state http.ConnState) {
			if state == http.StateNew {
				counted <- conn
			}
		},
	}
	go func() { _ = srv.Serve(listener) }()
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, DisableKeepAlives: true}}
	addr := raw.Addr().String()
	req, _ := http.NewRequest(http.MethodPost, "https://"+addr+"/submit", strings.NewReader("a=1"))
	req.Header.Set("Origin", "https://"+addr)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "https, same site" {
		t.Fatalf("page port: %q", body)
	}
	var first net.Conn
	select {
	case first = <-counted:
	case <-time.After(5 * time.Second):
		t.Fatal("connection not counted")
	}
	select {
	case gone := <-closed:
		if gone != first {
			t.Fatalf("closed %T is not the counted %T", gone, first)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing was not reported")
	}
}
