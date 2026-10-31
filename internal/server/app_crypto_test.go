package server

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

func TestAppCryptoFramesRoundTripAndRejectTampering(t *testing.T) {
	publicA, privateA, _ := box.GenerateKey(rand.Reader)
	publicB, privateB, _ := box.GenerateKey(rand.Reader)
	a := deriveAppCryptoKey(publicB, privateA, "POST", "/api/nodes/n/services")
	b := deriveAppCryptoKey(publicA, privateB, "POST", "/api/nodes/n/services")
	if a != b {
		t.Fatal("client and server derived different keys")
	}
	plain := bytes.Repeat([]byte("jarpilot-encrypted-stream"), 25000)
	var encrypted bytes.Buffer
	var nonce [16]byte
	copy(nonce[:], []byte("test-nonce-12345"))
	w := &appCryptoWriter{w: &encrypted, key: a, prefix: nonce}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(&appCryptoReader{r: bytes.NewReader(encrypted.Bytes()), key: b, prefix: nonce})
	if err != nil || !bytes.Equal(decoded, plain) {
		t.Fatalf("round trip: %v, %d bytes", err, len(decoded))
	}
	tampered := append([]byte(nil), encrypted.Bytes()...)
	tampered[10] ^= 1
	if _, err := io.ReadAll(&appCryptoReader{r: bytes.NewReader(tampered), key: b, prefix: nonce}); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	truncated := encrypted.Bytes()[:encrypted.Len()-20]
	if _, err := io.ReadAll(&appCryptoReader{r: bytes.NewReader(truncated), key: b, prefix: nonce}); err == nil {
		t.Fatal("missing final frame accepted")
	}
}

func TestEncryptedBrowserLoginKeepsSessionOffWire(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "admin-password-123", Token: "token"}
	hub := NewHub("token", paths.NodesFile())
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(hub, cfg, paths, nil, accounts)
	keyResponse := httptest.NewRecorder()
	h.ServeHTTP(keyResponse, httptest.NewRequest(http.MethodGet, "/api/crypto/key", nil))
	if keyResponse.Code != http.StatusOK {
		t.Fatalf("key endpoint: %d %s", keyResponse.Code, keyResponse.Body.String())
	}
	var info struct {
		PublicKey string `json:"public_key"`
	}
	if err := json.Unmarshal(keyResponse.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(info.PublicKey)
	if err != nil || len(raw) != 32 {
		t.Fatal("invalid server public key")
	}
	var serverPublic [32]byte
	copy(serverPublic[:], raw)
	clientPublic, clientPrivate, _ := box.GenerateKey(rand.Reader)
	request := func(method, path string, body []byte, session string) (*httptest.ResponseRecorder, [32]byte) {
		t.Helper()
		key := deriveAppCryptoKey(&serverPublic, clientPrivate, method, path)
		var input bytes.Buffer
		var nonce [16]byte
		_, _ = rand.Read(nonce[:])
		writer := &appCryptoWriter{w: &input, key: key, prefix: nonce}
		_, _ = writer.Write(body)
		_ = writer.Close()
		r := httptest.NewRequest(method, path, &input)
		r.Header.Set("X-JarPilot-Encrypted", "v1")
		r.Header.Set("X-JarPilot-Client-Key", base64.RawURLEncoding.EncodeToString(clientPublic[:]))
		r.Header.Set("X-JarPilot-Request-Nonce", base64.RawURLEncoding.EncodeToString(nonce[:]))
		if session != "" {
			var secretNonce [24]byte
			_, _ = rand.Read(secretNonce[:])
			sealed := secretbox.Seal(secretNonce[:], []byte(session), &secretNonce, &key)
			r.Header.Set("X-JarPilot-Session", base64.RawURLEncoding.EncodeToString(sealed))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w, key
	}
	login, key := request(http.MethodPost, "/api/login", []byte(`{"username":"admin","password":"admin-password-123"}`), "")
	if login.Code != http.StatusOK || login.Header().Get("Set-Cookie") != "" || login.Header().Get("X-JarPilot-Session-Update") == "" {
		t.Fatalf("login leaked session: %d %v", login.Code, login.Header())
	}
	decode := func(w *httptest.ResponseRecorder, key [32]byte) []byte {
		t.Helper()
		prefixRaw, err := base64.RawURLEncoding.DecodeString(w.Header().Get("X-JarPilot-Response-Nonce"))
		if err != nil || len(prefixRaw) != 16 {
			t.Fatal("missing response nonce")
		}
		var prefix [16]byte
		copy(prefix[:], prefixRaw)
		plain, err := io.ReadAll(&appCryptoReader{r: bytes.NewReader(w.Body.Bytes()), key: key, prefix: prefix})
		if err != nil {
			t.Fatal(err)
		}
		return plain
	}
	if !bytes.Contains(decode(login, key), []byte(`"role":"admin"`)) {
		t.Fatal("encrypted login response missing")
	}
	update, err := base64.RawURLEncoding.DecodeString(login.Header().Get("X-JarPilot-Session-Update"))
	if err != nil || len(update) < 40 {
		t.Fatal("bad encrypted session header")
	}
	var secretNonce [24]byte
	copy(secretNonce[:], update[:24])
	value, ok := secretbox.Open(nil, update[24:], &secretNonce, &key)
	if !ok {
		t.Fatal("session update did not decrypt")
	}
	var session struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(value, &session); err != nil || session.Value == "" {
		t.Fatalf("session: %v", err)
	}
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/", nil))
	if page.Code != http.StatusOK || !bytes.Contains(page.Body.Bytes(), []byte("JarPilot 控制台")) {
		t.Fatalf("login redirect cannot reach console without a plaintext cookie: %d", page.Code)
	}
	me, meKey := request(http.MethodGet, "/api/me", nil, session.Value)
	if me.Code != http.StatusOK || !bytes.Contains(decode(me, meKey), []byte(`"username":"admin"`)) {
		t.Fatalf("encrypted authenticated GET failed: %d", me.Code)
	}
	if me.Header().Get("Set-Cookie") != "" {
		t.Fatal("GET exposed cookie")
	}
}
