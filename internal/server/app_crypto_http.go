package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/crypto/nacl/secretbox"
)

type encryptedHTTPResponse struct {
	http.ResponseWriter
	stream      *appCryptoWriter
	prefix      [16]byte
	wroteHeader bool
	key         [32]byte
}

func (w *encryptedHTTPResponse) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.Header().Del("Content-Length")
	w.Header().Set("X-JarPilot-Encrypted", "v1")
	w.Header().Set("X-JarPilot-Response-Nonce", base64.RawURLEncoding.EncodeToString(w.prefix[:]))
	if cookies := (&http.Response{Header: w.Header()}).Cookies(); len(cookies) > 0 {
		for _, cookie := range cookies {
			if cookie.Name != sessionCookieName {
				continue
			}
			payload, _ := json.Marshal(map[string]any{"value": cookie.Value, "clear": cookie.MaxAge < 0 || cookie.Value == ""})
			var nonce [24]byte
			if _, err := rand.Read(nonce[:]); err == nil {
				sealed := secretbox.Seal(nonce[:], payload, &nonce, &w.key)
				w.Header().Set("X-JarPilot-Session-Update", base64.RawURLEncoding.EncodeToString(sealed))
			}
			w.Header().Del("Set-Cookie")
			break
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *encryptedHTTPResponse) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.stream.Write(data)
}

func (w *encryptedHTTPResponse) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *encryptedHTTPResponse) finish() error {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.stream.Close()
}

type cryptoReadCloser struct {
	io.Reader
	io.Closer
}

func (a *apiServer) serveAppCrypto(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if r.Header.Get("X-JarPilot-Encrypted") != "v1" {
		next.ServeHTTP(w, r)
		return
	}
	if len(r.URL.Path) < 5 || r.URL.Path[:5] != "/api/" || r.URL.Path == "/api/crypto/key" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("该地址不接受加密请求"))
		return
	}
	public, private, err := a.appCryptoKey()
	_ = public
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	clientRaw, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-JarPilot-Client-Key"))
	if err != nil || len(clientRaw) != 32 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("客户端加密公钥无效"))
		return
	}
	var client [32]byte
	copy(client[:], clientRaw)
	requestRaw, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-JarPilot-Request-Nonce"))
	if err != nil || len(requestRaw) != 16 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请求加密随机数无效"))
		return
	}
	var requestNonce, responseNonce [16]byte
	copy(requestNonce[:], requestRaw)
	if _, err := rand.Read(responseNonce[:]); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	key := deriveAppCryptoKey(&client, private, r.Method, r.URL.RequestURI())
	if !safeMethod(r.Method) {
		fingerprint := sha256.Sum256(append(append([]byte{}, client[:]...), requestNonce[:]...))
		a.cryptoState.seenMu.Lock()
		if a.cryptoState.seen == nil {
			a.cryptoState.seen = make(map[[32]byte]struct{})
		}
		_, repeated := a.cryptoState.seen[fingerprint]
		if !repeated {
			if len(a.cryptoState.seen) >= 10000 {
				a.cryptoState.seen = make(map[[32]byte]struct{})
			}
			a.cryptoState.seen[fingerprint] = struct{}{}
		}
		a.cryptoState.seenMu.Unlock()
		if repeated {
			writeErr(w, http.StatusConflict, fmt.Errorf("重复的加密请求已拒绝"))
			return
		}
	}
	r.Header.Del("Cookie")
	if header := r.Header.Get("X-JarPilot-Session"); header != "" {
		encoded, err := base64.RawURLEncoding.DecodeString(header)
		if err != nil || len(encoded) < 24+secretbox.Overhead {
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("加密会话凭据无效"))
			return
		}
		var nonce [24]byte
		copy(nonce[:], encoded[:24])
		value, ok := secretbox.Open(nil, encoded[24:], &nonce, &key)
		if !ok || len(value) < 32 || len(value) > 128 || strings.ContainsAny(string(value), ";\r\n") {
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("加密会话凭据无效"))
			return
		}
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: string(value)})
	}
	r.Header.Del("X-JarPilot-Session")
	if safeMethod(r.Method) {
		r.Body = http.NoBody
		r.ContentLength = 0
	} else {
		input := r.Body
		r.Body = cryptoReadCloser{Reader: &appCryptoReader{r: input, key: key, prefix: requestNonce}, Closer: input}
		r.ContentLength = -1
	}
	output := &encryptedHTTPResponse{ResponseWriter: w, prefix: responseNonce, key: key}
	output.stream = &appCryptoWriter{w: w, key: key, prefix: responseNonce}
	next.ServeHTTP(output, r)
	_ = output.finish()
}
