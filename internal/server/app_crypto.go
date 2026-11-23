package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"

	"jarpilot/internal/securefile"
)

const appCryptoChunkSize = 256 << 10

type appCryptoState struct {
	once    sync.Once
	private [32]byte
	public  [32]byte
	err     error
	seenMu  sync.Mutex
	seen    map[[32]byte]struct{}
}

func (a *apiServer) appCryptoKey() (*[32]byte, *[32]byte, error) {
	a.cryptoState.once.Do(func() {
		path := filepath.Join(a.paths.Base, "api-crypto.key")
		data, err := securefile.ReadFile(path)
		if os.IsNotExist(err) {
			if err := os.MkdirAll(a.paths.Base, 0o700); err != nil {
				a.cryptoState.err = err
				return
			}
			_, private, generateErr := box.GenerateKey(rand.Reader)
			if generateErr != nil {
				a.cryptoState.err = generateErr
				return
			}
			file, createErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if os.IsExist(createErr) {
				data, err = securefile.ReadFile(path)
			} else if createErr != nil {
				err = createErr
			} else {
				_, err = file.Write(private[:])
				if closeErr := file.Close(); err == nil {
					err = closeErr
				}
				data = private[:]
			}
		}
		if err != nil {
			a.cryptoState.err = err
			return
		}
		if len(data) != 32 {
			a.cryptoState.err = fmt.Errorf("API 加密私钥文件长度无效")
			return
		}
		copy(a.cryptoState.private[:], data)
		curve25519.ScalarBaseMult(&a.cryptoState.public, &a.cryptoState.private)
	})
	if a.cryptoState.err != nil {
		return nil, nil, a.cryptoState.err
	}
	return &a.cryptoState.public, &a.cryptoState.private, nil
}

func (a *apiServer) handleAppCryptoKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	public, _, err := a.appCryptoKey()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	fingerprint := sha256.Sum256(public[:])
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{
		"public_key":  base64.RawURLEncoding.EncodeToString(public[:]),
		"fingerprint": hex.EncodeToString(fingerprint[:]),
	})
}

func deriveAppCryptoKey(public *[32]byte, private *[32]byte, method, requestURI string) [32]byte {
	var shared [32]byte
	box.Precompute(&shared, public, private)
	material := make([]byte, 0, 32+len(method)+len(requestURI)+32)
	material = append(material, shared[:]...)
	material = append(material, []byte("jarpilot-api-body-v1\x00"+method+"\x00"+requestURI)...)
	sum := sha512.Sum512(material)
	var key [32]byte
	copy(key[:], sum[:32])
	return key
}

type appCryptoWriter struct {
	w        io.Writer
	key      [32]byte
	prefix   [16]byte
	sequence uint64
	closed   bool
}

func (c *appCryptoWriter) Write(p []byte) (int, error) {
	if c.closed {
		return 0, errors.New("encrypted stream is closed")
	}
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > appCryptoChunkSize {
			chunk = chunk[:appCryptoChunkSize]
		}
		if err := c.frame(chunk); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

func (c *appCryptoWriter) frame(plaintext []byte) error {
	var nonce [24]byte
	copy(nonce[:16], c.prefix[:])
	binary.LittleEndian.PutUint64(nonce[16:], c.sequence)
	c.sequence++
	ciphertext := secretbox.Seal(nil, plaintext, &nonce, &c.key)
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(ciphertext)))
	if _, err := c.w.Write(header[:]); err != nil {
		return err
	}
	_, err := c.w.Write(ciphertext)
	return err
}

func (c *appCryptoWriter) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	return c.frame(nil)
}

type appCryptoReader struct {
	r        io.Reader
	key      [32]byte
	prefix   [16]byte
	sequence uint64
	buffer   []byte
	finished bool
}

func (c *appCryptoReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(c.buffer) == 0 && !c.finished {
		var header [4]byte
		if _, err := io.ReadFull(c.r, header[:]); err != nil {
			return 0, fmt.Errorf("加密流提前结束: %w", err)
		}
		length := binary.BigEndian.Uint32(header[:])
		if length < secretbox.Overhead || length > appCryptoChunkSize+secretbox.Overhead {
			return 0, fmt.Errorf("加密分块长度无效")
		}
		ciphertext := make([]byte, length)
		if _, err := io.ReadFull(c.r, ciphertext); err != nil {
			return 0, fmt.Errorf("加密分块不完整: %w", err)
		}
		var nonce [24]byte
		copy(nonce[:16], c.prefix[:])
		binary.LittleEndian.PutUint64(nonce[16:], c.sequence)
		c.sequence++
		plaintext, ok := secretbox.Open(nil, ciphertext, &nonce, &c.key)
		if !ok {
			return 0, fmt.Errorf("加密分块认证失败")
		}
		if len(plaintext) == 0 {
			c.finished = true
			break
		}
		c.buffer = plaintext
	}
	if len(c.buffer) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.buffer)
	c.buffer = c.buffer[n:]
	return n, nil
}

func (a *apiServer) handleNaclScript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := naclFS.ReadFile("web/nacl-fast.min.js")
	if err != nil {
		http.Error(w, "crypto script unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (a *apiServer) handleAppCryptoClientScript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := appCryptoClientFS.ReadFile("web/app-crypto.js")
	if err != nil {
		http.Error(w, "crypto client unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
