package server

import (
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// findCertsPair looks in the certs folder of the data directory for the
// certificate (.crt) and private key (.key) to serve HTTPS with. A missing or
// empty folder means plain HTTP. One .crt and one .key are used as they are.
// With more, certificates are matched to keys by content: a CA certificate
// and its key, kept next to the certificate the CA signed, are passed over,
// and a tie goes to the pair sharing a name (server.crt and server.key). The
// files not used are returned as ignored.
func findCertsPair(dir string) (cert, key string, ignored []string, err error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return "", "", nil, nil
	}
	if err != nil {
		return "", "", nil, fmt.Errorf("读取证书文件夹 %s 失败: %w", dir, err)
	}
	var certs, keys []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".crt" && ext != ".key" {
			continue
		}
		// Follow links: a certificate renewed elsewhere is often linked in.
		if info, statErr := os.Stat(filepath.Join(dir, name)); statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if ext == ".crt" {
			certs = append(certs, name)
		} else {
			keys = append(keys, name)
		}
	}
	switch {
	case len(certs) == 0 && len(keys) == 0:
		return "", "", nil, nil
	case len(keys) == 0:
		return "", "", nil, fmt.Errorf("证书文件夹 %s 里有证书 %s，但没有私钥（.key 文件）。把私钥放进来后重启控制端；不用 HTTPS 就把证书移出这个文件夹", dir, strings.Join(certs, "、"))
	case len(certs) == 0:
		return "", "", nil, fmt.Errorf("证书文件夹 %s 里有私钥 %s，但没有证书（.crt 文件）。证书扩展名是 .pem 或 .cer 的，改成 .crt 后重启控制端", dir, strings.Join(keys, "、"))
	case len(certs) == 1 && len(keys) == 1:
		return filepath.Join(dir, certs[0]), filepath.Join(dir, keys[0]), nil, nil
	}
	type pair struct {
		cert, key string
		ca        bool
	}
	var pairs []pair
	for _, c := range certs {
		leaf := readLeafCertificate(filepath.Join(dir, c))
		if leaf == nil {
			continue
		}
		for _, k := range keys {
			if public := readPublicKey(filepath.Join(dir, k)); public != nil && public.Equal(leaf.PublicKey) {
				pairs = append(pairs, pair{cert: c, key: k, ca: leaf.IsCA})
			}
		}
	}
	if len(pairs) == 0 {
		return "", "", nil, fmt.Errorf("证书文件夹 %s 里的证书 %s 和私钥 %s 对不上，没有哪个私钥属于这些证书。私钥要用申请证书时生成的那个；设了密码的私钥要先去掉密码（openssl pkey -in 原文件 -out 新文件.key）", dir, strings.Join(certs, "、"), strings.Join(keys, "、"))
	}
	// A CA's own pair is not what browsers are shown, unless it is all there is
	// (openssl req -x509 marks a self-signed certificate as a CA).
	chosen := pairs[:0:0]
	for _, p := range pairs {
		if !p.ca {
			chosen = append(chosen, p)
		}
	}
	if len(chosen) == 0 {
		chosen = pairs
	}
	if len(chosen) > 1 {
		var named []pair
		for _, p := range chosen {
			if strings.TrimSuffix(p.cert, filepath.Ext(p.cert)) == strings.TrimSuffix(p.key, filepath.Ext(p.key)) {
				named = append(named, p)
			}
		}
		if len(named) == 1 {
			chosen = named
		}
	}
	if len(chosen) != 1 {
		var list []string
		for _, p := range chosen {
			list = append(list, p.cert+" 和 "+p.key)
		}
		return "", "", nil, fmt.Errorf("证书文件夹 %s 里有 %d 对证书和私钥（%s），分不清用哪一对。只留要用的那一对，或让它的证书和私钥同名（如 server.crt 和 server.key）", dir, len(chosen), strings.Join(list, "；"))
	}
	cert, key = chosen[0].cert, chosen[0].key
	for _, name := range append(certs, keys...) {
		if name != cert && name != key {
			ignored = append(ignored, name)
		}
	}
	return filepath.Join(dir, cert), filepath.Join(dir, key), ignored, nil
}

// maxCertsFileSize bounds what is read from the certs folder: certificate
// chains and keys are a few kilobytes.
const maxCertsFileSize = 1 << 20

func readCertsFile(path string) []byte {
	if info, err := os.Stat(path); err != nil || info.Size() > maxCertsFileSize {
		return nil
	}
	data, _ := os.ReadFile(path)
	return data
}

// readLeafCertificate is the first certificate of a PEM file, nil if none.
func readLeafCertificate(path string) *x509.Certificate {
	block := pemBlock(readCertsFile(path), func(t string) bool { return t == "CERTIFICATE" })
	if block == nil {
		return nil
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return leaf
}

// readPublicKey is the public half of an unencrypted PEM private key, nil
// when the file holds none.
func readPublicKey(path string) interface{ Equal(crypto.PublicKey) bool } {
	block := pemBlock(readCertsFile(path), isPrivateKeyType)
	if block == nil {
		return nil
	}
	var private any
	var err error
	switch block.Type {
	case "RSA PRIVATE KEY":
		private, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		private, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		private, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	}
	if err != nil {
		return nil
	}
	signer, ok := private.(crypto.Signer)
	if !ok {
		return nil
	}
	public, _ := signer.Public().(interface{ Equal(crypto.PublicKey) bool })
	return public
}

// loadServerCertificate reads the pair the Server serves HTTPS with, and says
// what is wrong in the terms of the files people are given: binary (DER)
// certificates, keys with a password, files swapped or not belonging together.
func loadServerCertificate(certFile, keyFile string) (tls.Certificate, error) {
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("读取证书 %s 失败: %w", certFile, err)
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("读取私钥 %s 失败: %w", keyFile, err)
	}
	if pemBlock(certPEM, func(t string) bool { return t == "CERTIFICATE" }) == nil {
		if pemBlock(certPEM, isPrivateKeyType) != nil {
			return tls.Certificate{}, fmt.Errorf("证书 %s 里是私钥，不是证书；请检查 .crt 和 .key 是否放反了", certFile)
		}
		return tls.Certificate{}, fmt.Errorf("证书 %s 不是 PEM 格式：应是以 -----BEGIN CERTIFICATE----- 开头的文本文件。二进制（DER）证书可用 openssl x509 -inform der -in 原文件 -out 新文件.crt 转换", certFile)
	}
	block := pemBlock(keyPEM, isPrivateKeyType)
	if block == nil {
		if pemBlock(keyPEM, func(t string) bool { return t == "CERTIFICATE" }) != nil {
			return tls.Certificate{}, fmt.Errorf("私钥 %s 里是证书，不是私钥；请检查 .crt 和 .key 是否放反了", keyFile)
		}
		return tls.Certificate{}, fmt.Errorf("私钥 %s 不是 PEM 格式：应是以 -----BEGIN ... PRIVATE KEY----- 开头的文本文件", keyFile)
	}
	if block.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED") {
		return tls.Certificate{}, fmt.Errorf("私钥 %s 设了密码，控制端无法使用。先去掉密码：openssl pkey -in 原文件 -out 新文件.key，再用新文件", keyFile)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		if strings.Contains(err.Error(), "does not match") {
			return tls.Certificate{}, fmt.Errorf("证书 %s 和私钥 %s 不是一对：私钥要用申请这张证书时生成的那个；证书文件里有多张证书时，本机证书要放在最前面", certFile, keyFile)
		}
		return tls.Certificate{}, fmt.Errorf("证书 %s 或私钥 %s 无效: %w", certFile, keyFile, err)
	}
	return pair, nil
}

func isPrivateKeyType(t string) bool { return strings.HasSuffix(t, "PRIVATE KEY") }

func pemBlock(data []byte, match func(string) bool) *pem.Block {
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return nil
		}
		if match(block.Type) {
			return block
		}
	}
}

// certificateWarning describes a certificate browsers will refuse even though
// the Server can serve it; empty when it is within its validity period.
func certificateWarning(pair tls.Certificate, file string, now time.Time) string {
	if len(pair.Certificate) == 0 {
		return ""
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return ""
	}
	switch {
	case now.After(leaf.NotAfter):
		return fmt.Sprintf("证书 %s 已于 %s 过期，浏览器会提示不安全，请换新证书", file, leaf.NotAfter.Local().Format("2006-01-02 15:04"))
	case now.Before(leaf.NotBefore):
		return fmt.Sprintf("证书 %s 要到 %s 才生效，在此之前浏览器会提示不安全；也请检查本机时间", file, leaf.NotBefore.Local().Format("2006-01-02 15:04"))
	}
	return ""
}

// httpsListener serves HTTPS and plain HTTP on one port, telling them apart by
// the first byte a client sends. Agents and parent Servers set up with ws://
// or http:// before HTTPS was switched on keep connecting; browsers opening a
// page over HTTP are sent to HTTPS by redirectToHTTPS.
type httpsListener struct {
	net.Listener
	config *tls.Config
	conns  chan net.Conn
	errs   chan error
	done   chan struct{}
	once   sync.Once
}

// sniffTimeout bounds the wait for a client's first byte; clients still
// waiting are dropped, as the HTTP server drops them at ReadHeaderTimeout.
const sniffTimeout = 10 * time.Second

func newHTTPSListener(inner net.Listener, config *tls.Config) *httpsListener {
	l := &httpsListener{Listener: inner, config: config, conns: make(chan net.Conn), errs: make(chan error), done: make(chan struct{})}
	go l.acceptLoop()
	return l
}

// acceptLoop hands each connection to its own sniffer, so a client that
// connects and stays silent does not hold up the clients behind it.
func (l *httpsListener) acceptLoop() {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			select {
			case l.errs <- err:
			case <-l.done:
				return
			}
			// Like http.Server, keep going after errors such as running out of
			// file handles; the server backs off before calling Accept again,
			// and the unbuffered send above waits for that call.
			if te, ok := err.(interface{ Temporary() bool }); ok && te.Temporary() {
				continue
			}
			return
		}
		go l.sniff(conn)
	}
}

func (l *httpsListener) sniff(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(sniffTimeout))
	first := make([]byte, 1)
	if _, err := io.ReadFull(conn, first); err != nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var out net.Conn = &sniffedConn{Conn: conn, first: first}
	if first[0] == 0x16 { // TLS handshake record
		out = tls.Server(out, l.config)
	}
	select {
	case l.conns <- out:
	case <-l.done:
		_ = out.Close()
	}
}

func (l *httpsListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case err := <-l.errs:
		return nil, err
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *httpsListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

// sniffedConn gives back the byte read to tell TLS from plain HTTP.
type sniffedConn struct {
	net.Conn
	first []byte
}

func (c *sniffedConn) Read(p []byte) (int, error) {
	if len(c.first) > 0 {
		n := copy(p, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// redirectToHTTPS sends a browser that opens the console or login page over
// plain HTTP to the same address over HTTPS. Only these pages move: API calls,
// Agent connections and downloads still work over plain HTTP, so Agents,
// parent Servers and scripts set up with ws:// or http:// carry on.
func (a *apiServer) redirectToHTTPS(w http.ResponseWriter, r *http.Request) bool {
	if r.TLS != nil || !a.cfg.tlsEnabled() || (r.Method != http.MethodGet && r.Method != http.MethodHead) || r.Host == "" {
		return false
	}
	// A proxy in front already speaks HTTPS to the browser; sending it to
	// HTTPS again would loop.
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return false
	}
	path := r.URL.Path
	if base := a.cfg.BasePath; base != "" && (path == base || strings.HasPrefix(path, base+"/")) {
		path = strings.TrimPrefix(path, base)
	}
	switch path {
	case "", "/", "/login", "/login/":
	default:
		return false
	}
	// Found, not Moved Permanently: browsers keep a permanent redirect, and the
	// page would stay unreachable after the certificate is taken away.
	http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusFound)
	return true
}
