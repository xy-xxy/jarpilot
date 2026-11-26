package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

// childClient talks to a child controller's HTTP API the way the browser
// does: every request is wrapped in the application-layer encryption and
// authenticated by an encrypted session, so a plain-HTTP link does not expose
// the account password, the session or any machine data to passive capture.
// The child's API key is pinned on first contact; a changed key is refused.
type childClient struct {
	base       *url.URL // scheme://host[/base path], no trailing slash
	username   string
	password   string
	pinned     string // hex SHA-256 of the child's API public key; "" = learn
	http       *http.Client
	onLearnKey func(fingerprint string)

	loginMu    sync.Mutex // one login at a time; session and CSRF change together
	mu         sync.Mutex
	serverKey  *[32]byte
	session    string
	csrf       string
	role       string // the stored account's role on the child, from its last login
	roleName   string
	loginAfter time.Time // no login attempts before this time (backoff)
	loginFails int
}

var (
	errChildKeyChanged = errors.New("下级控制端的加密公钥与添加时记录的不一致，可能连到了别的控制端或其数据目录被重建；确认无误后在“下级控制端”中点“重新信任”")
	errChildAuth       = errors.New("下级控制端账号或密码错误")
)

// childAuthError reports that the child refused the stored account.
type childAuthError struct{ msg string }

func (e *childAuthError) Error() string { return e.msg }

func parseChildURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("请填写下级控制端地址")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("下级控制端地址格式应为 http(s)://IP:端口[/路径]")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	if strings.Contains(u.Path, "//") || strings.Contains(u.Path, "/../") || strings.HasSuffix(u.Path, "/..") {
		return nil, fmt.Errorf("下级控制端地址路径无效")
	}
	return u, nil
}

func newChildHTTPClient(caPEM string) (*http.Client, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if strings.TrimSpace(caPEM) != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(caPEM)) {
			return nil, fmt.Errorf("CA 证书不是有效的 PEM")
		}
		tlsCfg.RootCAs = pool
	}
	transport := &http.Transport{
		Proxy:                 nil, // offline networks: never route through an environment proxy
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       tlsCfg,
		TLSHandshakeTimeout:   10 * time.Second,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, nil
}

func (c *childClient) endpoint(uri string) string {
	return c.base.Scheme + "://" + c.base.Host + c.base.EscapedPath() + uri
}

// fetchKey reads the child's API public key and checks it against the pin.
func (c *childClient) fetchKey(ctx context.Context) (*[32]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/api/crypto/key"), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("连接下级控制端失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", fmt.Errorf("下级控制端版本过旧，不支持接口加密（需 0.57.0 或更高版本）")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("读取下级控制端加密公钥失败: HTTP %d（请确认地址指向 JarPilot 控制端）", resp.StatusCode)
	}
	var out struct {
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out); err != nil {
		return nil, "", fmt.Errorf("下级控制端返回的加密公钥格式无效，请确认地址指向 JarPilot 控制端")
	}
	raw, err := base64.RawURLEncoding.DecodeString(out.PublicKey)
	if err != nil || len(raw) != 32 {
		return nil, "", fmt.Errorf("下级控制端加密公钥无效")
	}
	var key [32]byte
	copy(key[:], raw)
	sum := sha256.Sum256(key[:])
	fingerprint := hex.EncodeToString(sum[:])
	return &key, fingerprint, nil
}

func (c *childClient) ensureKey(ctx context.Context) (*[32]byte, error) {
	c.mu.Lock()
	key := c.serverKey
	c.mu.Unlock()
	if key != nil {
		return key, nil
	}
	key, fingerprint, err := c.fetchKey(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.pinned != "" && c.pinned != fingerprint {
		c.mu.Unlock()
		return nil, errChildKeyChanged
	}
	learned := c.pinned == ""
	c.pinned = fingerprint
	c.serverKey = key
	learn := c.onLearnKey
	c.mu.Unlock()
	if learned && learn != nil {
		learn(fingerprint)
	}
	return key, nil
}

// childResponse is a decrypted response; Body must be closed.
type childResponse struct {
	StatusCode int
	Header     http.Header
	Body       io.ReadCloser
}

type childRequest struct {
	method string
	uri    string // path?query below the child's base path, escaped
	header http.Header
	body   []byte    // replayable body (or nil)
	stream io.Reader // non-replayable body; used when body is nil
	auth   bool      // attach the session (false only for login)

	// During a login the new session stays private until its CSRF token is
	// known: session overrides the shared one and captured receives updates.
	session  string
	captured *string
}

// send performs one encrypted round trip.
func (c *childClient) send(ctx context.Context, in childRequest) (*childResponse, error) {
	serverKey, err := c.ensureKey(ctx)
	if err != nil {
		return nil, err
	}
	clientPublic, clientPrivate, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var requestNonce [16]byte
	if _, err := rand.Read(requestNonce[:]); err != nil {
		return nil, err
	}
	key := deriveAppCryptoKey(serverKey, clientPrivate, in.method, in.uri)
	var body io.Reader
	safe := safeMethod(in.method)
	if !safe {
		var source io.Reader = bytes.NewReader(in.body)
		if in.body == nil && in.stream != nil {
			source = in.stream
		}
		if in.body != nil || in.stream == nil {
			var buffer bytes.Buffer
			writer := &appCryptoWriter{w: &buffer, key: key, prefix: requestNonce}
			if _, err := io.Copy(writer, source); err != nil {
				return nil, err
			}
			if err := writer.Close(); err != nil {
				return nil, err
			}
			body = &buffer
		} else {
			pipeReader, pipeWriter := io.Pipe()
			go func() {
				writer := &appCryptoWriter{w: pipeWriter, key: key, prefix: requestNonce}
				_, err := io.Copy(writer, source)
				if err == nil {
					err = writer.Close()
				}
				_ = pipeWriter.CloseWithError(err)
			}()
			body = pipeReader
		}
	}
	req, err := http.NewRequestWithContext(ctx, in.method, c.endpoint(in.uri), body)
	if err != nil {
		return nil, err
	}
	if buffer, ok := body.(*bytes.Buffer); ok {
		req.ContentLength = int64(buffer.Len())
	}
	for name, values := range in.header {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	req.Header.Set("X-JarPilot-Encrypted", "v1")
	req.Header.Set("X-JarPilot-Client-Key", base64.RawURLEncoding.EncodeToString(clientPublic[:]))
	req.Header.Set("X-JarPilot-Request-Nonce", base64.RawURLEncoding.EncodeToString(requestNonce[:]))
	c.mu.Lock()
	session, csrf := c.session, c.csrf
	c.mu.Unlock()
	if in.session != "" {
		session, csrf = in.session, ""
	}
	if in.auth && session != "" {
		var nonce [24]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		req.Header.Set("X-JarPilot-Session", base64.RawURLEncoding.EncodeToString(secretbox.Seal(nonce[:], []byte(session), &nonce, &key)))
		if !safe && csrf != "" {
			req.Header.Set("X-JarPilot-CSRF", csrf)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接下级控制端失败: %w", err)
	}
	if resp.Header.Get("X-JarPilot-Encrypted") != "v1" {
		// Errors raised before the encryption layer (or by a reverse proxy in
		// front of the child) arrive in plain text.
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil, fmt.Errorf("下级控制端未返回加密响应，请检查其版本或前置代理")
		}
		return &childResponse{StatusCode: resp.StatusCode, Header: resp.Header, Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
	responseNonce, err := base64.RawURLEncoding.DecodeString(resp.Header.Get("X-JarPilot-Response-Nonce"))
	if err != nil || len(responseNonce) != 16 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("下级控制端加密响应缺少随机数")
	}
	if update := resp.Header.Get("X-JarPilot-Session-Update"); update != "" {
		if err := c.applySessionUpdate(update, &key, in.captured); err != nil {
			_ = resp.Body.Close()
			return nil, err
		}
	}
	reader := &appCryptoReader{r: resp.Body, key: key}
	copy(reader.prefix[:], responseNonce)
	return &childResponse{StatusCode: resp.StatusCode, Header: resp.Header, Body: cryptoReadCloser{Reader: reader, Closer: resp.Body}}, nil
}

func (c *childClient) applySessionUpdate(encoded string, key *[32]byte, captured *string) error {
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(data) < 24+secretbox.Overhead {
		return fmt.Errorf("下级控制端会话更新无效")
	}
	var nonce [24]byte
	copy(nonce[:], data[:24])
	plain, ok := secretbox.Open(nil, data[24:], &nonce, key)
	if !ok {
		return fmt.Errorf("下级控制端会话更新认证失败")
	}
	var update struct {
		Value string `json:"value"`
		Clear bool   `json:"clear"`
	}
	if json.Unmarshal(plain, &update) != nil {
		return fmt.Errorf("下级控制端会话更新格式无效")
	}
	if captured != nil {
		if !update.Clear {
			*captured = update.Value
		}
		return nil
	}
	c.mu.Lock()
	if update.Clear {
		c.session, c.csrf = "", ""
	} else {
		c.session = update.Value
	}
	c.mu.Unlock()
	return nil
}

func readChildError(resp *childResponse) string {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	var out struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &out) == nil && out.Error != "" {
		return out.Error
	}
	text := strings.TrimSpace(string(data))
	if len(text) > 200 {
		text = text[:200]
	}
	if text == "" {
		text = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return text
}

// login opens a session with the stored account unless another goroutine
// already replaced the session stale (pass "" to force one). Logins are
// serialized and the session is published together with its CSRF token.
// Failed logins back off so a wrong password does not hammer the child's
// login limiter.
func (c *childClient) login(ctx context.Context, stale string) error {
	c.loginMu.Lock()
	defer c.loginMu.Unlock()
	c.mu.Lock()
	if c.session != "" && c.csrf != "" && c.session != stale {
		c.mu.Unlock()
		return nil
	}
	if wait := time.Until(c.loginAfter); wait > 0 {
		c.mu.Unlock()
		return &childAuthError{msg: fmt.Sprintf("%v（%d 秒后重试登录）", errChildAuth, int(wait.Seconds())+1)}
	}
	c.mu.Unlock()
	body, _ := json.Marshal(map[string]string{"username": c.username, "password": c.password})
	var session string
	resp, err := c.send(ctx, childRequest{method: http.MethodPost, uri: "/api/login", header: http.Header{"Content-Type": {"application/json"}}, body: body, captured: &session})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		message := readChildError(resp)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusTooManyRequests {
			c.mu.Lock()
			c.loginFails++
			backoff := time.Duration(30*c.loginFails) * time.Second
			if backoff > 10*time.Minute {
				backoff = 10 * time.Minute
			}
			c.loginAfter = time.Now().Add(backoff)
			c.mu.Unlock()
			return &childAuthError{msg: "下级控制端登录失败：" + message}
		}
		return fmt.Errorf("下级控制端登录失败：%s", message)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if session == "" {
		return fmt.Errorf("下级控制端登录后未返回会话")
	}
	me, err := c.send(ctx, childRequest{method: http.MethodGet, uri: "/api/me", auth: true, session: session})
	if err != nil {
		return err
	}
	if me.StatusCode != http.StatusOK {
		return fmt.Errorf("读取下级控制端账号信息失败：%s", readChildError(me))
	}
	var identity struct {
		CSRF     string `json:"csrf"`
		Role     string `json:"role"`
		RoleName string `json:"role_name"`
	}
	err = json.NewDecoder(io.LimitReader(me.Body, 64<<10)).Decode(&identity)
	_ = me.Body.Close()
	if err != nil || identity.CSRF == "" {
		return fmt.Errorf("下级控制端账号信息格式无效")
	}
	c.mu.Lock()
	c.session, c.csrf = session, identity.CSRF
	c.role, c.roleName = identity.Role, identity.RoleName
	c.loginFails = 0
	c.loginAfter = time.Time{}
	c.mu.Unlock()
	return nil
}

// account reports the stored account's role on the child as of the last
// login; empty before the first one.
func (c *childClient) account() (role, roleName string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.role, c.roleName
}

func (c *childClient) hasSession() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session != "" && c.csrf != ""
}

func (c *childClient) dropSession(stale string) {
	c.mu.Lock()
	if c.session == stale {
		c.session, c.csrf = "", ""
	}
	c.mu.Unlock()
}

// do sends an authenticated request, logging in first when needed. A 401 on a
// replayable request (no streamed body) logs in again and retries once.
func (c *childClient) do(ctx context.Context, in childRequest) (*childResponse, error) {
	in.auth = true
	if !c.hasSession() {
		if err := c.login(ctx, ""); err != nil {
			return nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		c.mu.Lock()
		used := c.session
		c.mu.Unlock()
		resp, err := c.send(ctx, in)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusUnauthorized {
			return resp, nil
		}
		message := readChildError(resp)
		if attempt > 0 || (in.body == nil && in.stream != nil) {
			c.dropSession(used)
			return nil, &childAuthError{msg: "下级控制端会话失效：" + message}
		}
		if err := c.login(ctx, used); err != nil {
			return nil, err
		}
	}
}

// getJSON GETs uri and decodes a JSON reply of at most limit bytes.
func (c *childClient) getJSON(ctx context.Context, uri string, limit int64, out any) (http.Header, error) {
	resp, err := c.do(ctx, childRequest{method: http.MethodGet, uri: uri})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.Header, &childStatusError{status: resp.StatusCode, msg: readChildError(resp)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp.Header, fmt.Errorf("读取下级控制端响应失败: %w", err)
	}
	if int64(len(data)) > limit {
		return resp.Header, fmt.Errorf("下级控制端响应过大")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return resp.Header, fmt.Errorf("下级控制端响应格式无效: %w", err)
	}
	return resp.Header, nil
}

type childStatusError struct {
	status int
	msg    string
}

func (e *childStatusError) Error() string { return e.msg }
