package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// freeConsolePorts returns the start of 64 ports nothing listens on, as far
// as a quick look can tell.
func freeConsolePorts(t *testing.T) int {
	t.Helper()
	for attempt := 0; attempt < 20; attempt++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		start := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		if start+63 < 65535 {
			return start
		}
	}
	t.Skip("no free console port range")
	return 0
}

// hostRewritingForwarder passes requests on to target with Host set to the
// target, as nginx does by default and as many port forwarders do.
func hostRewritingForwarder(t *testing.T, target string) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	origin, _ := url.Parse(target)
	proxy := httputil.NewSingleHostReverseProxy(origin)
	var mu sync.Mutex
	var seen []*http.Request
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		arrived := r.Clone(r.Context()) // as it reached the forwarder
		director(r)
		r.Host = origin.Host
		mu.Lock()
		seen = append(seen, arrived)
		mu.Unlock()
	}
	server := httptest.NewServer(proxy)
	t.Cleanup(server.Close)
	return server, &seen
}

type fakeConsolePage struct {
	mu   sync.Mutex
	seen []*http.Request
	form []string
}

func (f *fakeConsolePage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.seen = append(f.seen, r.Clone(r.Context()))
	f.form = append(f.form, r.PostForm.Get("ticket"))
	f.mu.Unlock()
	if r.URL.Path == consoleLoginPath && r.Method == http.MethodPost {
		http.SetCookie(w, &http.Cookie{Name: "jarpilot_console_test", Value: "child-console", Path: "/"})
		http.Redirect(w, r, "/ui/", http.StatusSeeOther)
		return
	}
	fmt.Fprintf(w, "page %s relayed=%v token=%q", r.URL.Path, consoleRelayed(r), r.Header.Get(consoleRelayTokenHeader))
}

// A child from this version serves its console pages through its web
// address when a parent asks, so a parent that reaches the child through a
// port forwarder or proxy (which changes Host and passes only that one port)
// opens them: this used to fail with "下级控制端返回的页面地址不属于该控制端".
func TestChildConsolePagesGoThroughTheChildWebAddress(t *testing.T) {
	child, childHandler, _ := newTestController(t, "child-admin-password")
	child.cfg.BasePath = "/jp"
	childServer := httptest.NewServer(childHandler)
	t.Cleanup(childServer.Close)
	forwarder, forwarded := hostRewritingForwarder(t, childServer.URL)
	page := &fakeConsolePage{}
	token, _ := randomSessionValue()
	child.consoles.mu.Lock()
	child.consoles.items["n1\x00@crest"] = &consolePortal{server: &http.Server{Handler: page}, relayToken: token}
	child.consoles.mu.Unlock()

	// The child: only a parent's request gets the token; pages need it and
	// keep the middleware's own headers.
	ask := httptest.NewRequest(http.MethodPost, "/api/nodes/n1/nginx/console", nil)
	if reply := child.consoles.consoleReply(ask, "n1", "@crest", map[string]any{}); reply["relay"] != nil {
		t.Fatal("relay token given without being asked")
	}
	ask.Header.Set(consoleRelayAsk, "1")
	if reply := child.consoles.consoleReply(ask, "n1", "@crest", map[string]any{}); reply["relay"] != token {
		t.Fatalf("relay token not given: %v", reply)
	}
	direct := func(path, token string) *http.Response {
		r, _ := http.NewRequest(http.MethodGet, childServer.URL+path, nil)
		r.Header.Set(consoleRelayTokenHeader, token)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := direct("/jp/ui/a", token)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != `page /ui/a relayed=true token=""` || resp.Header.Get("Content-Security-Policy") != "" {
		t.Fatalf("relayed page: %d %q csp=%q", resp.StatusCode, body, resp.Header.Get("Content-Security-Policy"))
	}
	if resp := direct("/jp/ui/a", strings.Repeat("x", 43)); resp.StatusCode != http.StatusGone {
		t.Fatalf("unknown token: %d", resp.StatusCode)
	}
	if resp := direct("/elsewhere", token); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("outside the base path: %d", resp.StatusCode)
	}

	// The parent reaches the child only through the forwarder, under a name
	// the child never sees.
	parent, parentHandler, _ := newTestController(t, "parent-admin-password")
	parent.cfg.ListenAddr = "127.0.0.1:7700"
	parent.cfg.ConsolePortStart = freeConsolePorts(t)
	t.Cleanup(func() { parent.children.relays.closeAll() })
	fwd, _ := url.Parse(forwarder.URL)
	state, err := parent.children.newState(childServerConfig{ID: "a1b2c3d4", Name: "c", URL: "http://localhost:" + fwd.Port() + "/jp", Username: "admin", Password: "child-admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRecorder()
	parentHandler.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/login", strings.NewReader(`{"username":"admin","password":"parent-admin-password"}`)))
	if login.Code != http.StatusOK {
		t.Fatalf("parent login: %d %s", login.Code, login.Body.String())
	}
	open := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/nodes/a1b2c3d4~n1/nginx/console", nil)
	for _, cookie := range login.Result().Cookies() {
		open.AddCookie(cookie)
	}
	childReply, _ := json.Marshal(map[string]string{"url": "http://127.0.0.1:" + strconv.Itoa(childServer.Listener.Addr().(*net.TCPAddr).Port) + "/ui/", "ticket": "child-ticket", "relay": token})
	rewritten, err := parent.relayConsoleURL(open, state, "a1b2c3d4~n1", "crest", childReply)
	if err != nil {
		t.Fatalf("parent refused the child's console: %v", err)
	}
	var opened map[string]any
	_ = json.Unmarshal(rewritten, &opened)
	if opened["relay"] != nil {
		t.Fatalf("the child's token was passed to the browser: %v", opened)
	}
	pageURL, _ := url.Parse(opened["url"].(string))
	origin := pageURL.Scheme + "://" + pageURL.Host
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	// Another site cannot post to the relay.
	forged, _ := http.NewRequest(http.MethodPost, origin+consoleLoginPath, strings.NewReader("ticket="+url.QueryEscape(opened["ticket"].(string))))
	forged.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	forged.Header.Set("Origin", "http://evil.example")
	if resp, err := browser.Do(forged); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site post: %v %v", resp, err)
	}
	signIn, _ := http.NewRequest(http.MethodPost, origin+consoleLoginPath, strings.NewReader("ticket="+url.QueryEscape(opened["ticket"].(string))))
	signIn.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	signIn.Header.Set("Origin", origin)
	resp, err = browser.Do(signIn)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != `page /ui/ relayed=true token=""` {
		t.Fatalf("page through the parent: %d %q", resp.StatusCode, body)
	}
	page.mu.Lock()
	signedIn := false
	for i, r := range page.seen {
		if r.Method == http.MethodPost && r.URL.Path == consoleLoginPath {
			signedIn = page.form[i] == "child-ticket" && consoleRelayed(r)
		}
	}
	page.mu.Unlock()
	if !signedIn {
		t.Fatal("the child's portal did not get its own ticket through the relay")
	}
	// The parent addressed the forwarder by the name it is configured with
	// (a proxy routes by it), under the child's base path.
	relayed := 0
	for _, r := range *forwarded {
		if r.Header.Get(consoleRelayTokenHeader) != "" {
			relayed++
			if !strings.HasPrefix(r.URL.Path, "/jp/") || r.Host != "localhost:"+fwd.Port() {
				t.Fatalf("relayed request %s %s with Host %s", r.Method, r.URL.Path, r.Host)
			}
		}
	}
	if relayed < 2 {
		t.Fatalf("%d page requests went through the child's web address", relayed)
	}

	// A Server above the parent reaches the parent's relay the same way.
	nested := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/nodes/a1b2c3d4~n1/nginx/console", nil)
	nested.Header.Set(consoleRelayAsk, "1")
	for _, cookie := range login.Result().Cookies() {
		nested.AddCookie(cookie)
	}
	again, err := parent.relayConsoleURL(nested, state, "a1b2c3d4~n1", "crest", childReply)
	if err != nil {
		t.Fatal(err)
	}
	var above map[string]any
	_ = json.Unmarshal(again, &above)
	upper, _ := above["relay"].(string)
	if upper == "" || upper == token {
		t.Fatalf("no relay token of the parent's own: %v", above)
	}
	r := httptest.NewRequest(http.MethodGet, "http://parent.example/ui/", nil)
	r.Header.Set(consoleRelayTokenHeader, upper)
	w := httptest.NewRecorder()
	parentHandler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized { // the parent's relay, asking for its own login
		t.Fatalf("parent's relay through its web address: %d %s", w.Code, w.Body.String())
	}
}

// An older child names the host it was asked by. The parent now uses only the
// port and connects on the host it is configured with, so a forwarder that
// changes Host no longer stops the page; if the port cannot be reached, the
// error says what to open or upgrade.
func TestOlderChildConsoleUsesTheConfiguredHost(t *testing.T) {
	older := &fakeConsolePage{}
	console := httptest.NewServer(older)
	t.Cleanup(console.Close)
	consolePort := console.Listener.Addr().(*net.TCPAddr).Port
	parent, parentHandler, _ := newTestController(t, "parent-admin-password")
	parent.cfg.ListenAddr = "127.0.0.1:7700"
	parent.cfg.ConsolePortStart = freeConsolePorts(t)
	t.Cleanup(func() { parent.children.relays.closeAll() })
	state, err := parent.children.newState(childServerConfig{ID: "a1b2c3d4", Name: "c", URL: "http://localhost:7711/jp", Username: "admin", Password: "x"})
	if err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRecorder()
	parentHandler.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/login", strings.NewReader(`{"username":"admin","password":"parent-admin-password"}`)))
	open := func(reply string, ask ...bool) (map[string]any, error) {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7700/api/nodes/a1b2c3d4~n1/nginx/console", nil)
		if len(ask) > 0 {
			r.Header.Set(consoleRelayAsk, "1")
		}
		for _, cookie := range login.Result().Cookies() {
			r.AddCookie(cookie)
		}
		data, err := parent.relayConsoleURL(r, state, "a1b2c3d4~n1", "crest", []byte(reply))
		var out map[string]any
		_ = json.Unmarshal(data, &out)
		return out, err
	}
	// The child says 10.9.9.9 (what it saw in Host); the parent uses localhost.
	opened, err := open(`{"url":"http://10.9.9.9:` + strconv.Itoa(consolePort) + `/ui/","ticket":"child-ticket"}`)
	if err != nil {
		t.Fatalf("older child's console refused: %v", err)
	}
	pageURL, _ := url.Parse(opened["url"].(string))
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	signIn, _ := http.NewRequest(http.MethodPost, pageURL.Scheme+"://"+pageURL.Host+consoleLoginPath, strings.NewReader("ticket="+url.QueryEscape(opened["ticket"].(string))))
	signIn.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := browser.Do(signIn)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.HasPrefix(body, []byte("page /ui/ relayed=false")) {
		t.Fatalf("older child's page: %d %q", resp.StatusCode, body)
	}
	// Relayed further up (this Server is itself a child): the Server above
	// checked the page's origin, and the older child would compare it with a
	// Host it never sees, so it is not passed on.
	above, err := open(`{"url":"http://10.9.9.9:`+strconv.Itoa(consolePort)+`/ui/","ticket":"child-ticket"}`, true)
	if err != nil || above["relay"] == nil {
		t.Fatalf("no relay token for the Server above: %v %v", above, err)
	}
	up := httptest.NewRequest(http.MethodPost, "http://child.example"+consoleLoginPath, strings.NewReader("ticket="+url.QueryEscape(above["ticket"].(string))))
	up.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	up.Header.Set("Origin", "http://top.example:17900")
	up.Header.Set("Referer", "http://top.example:17900/_jarpilot/console-login")
	up.Header.Set(consoleRelayTokenHeader, above["relay"].(string))
	w := httptest.NewRecorder()
	parentHandler.ServeHTTP(w, up)
	older.mu.Lock()
	last := older.seen[len(older.seen)-1]
	older.mu.Unlock()
	if w.Code != http.StatusSeeOther || last.Method != http.MethodPost || last.Header.Get("Origin") != "" || last.Header.Get("Referer") != "" {
		t.Fatalf("relayed from above: %d %s, older child saw Origin %q Referer %q", w.Code, w.Body.String(), last.Header.Get("Origin"), last.Header.Get("Referer"))
	}
	// Nothing listens on this port: the error names it and the way out.
	closed := freeConsolePorts(t)
	opened, err = open(`{"url":"http://10.9.9.9:` + strconv.Itoa(closed) + `/ui/","ticket":"child-ticket"}`)
	if err != nil {
		t.Fatal(err)
	}
	pageURL, _ = url.Parse(opened["url"].(string))
	signIn, _ = http.NewRequest(http.MethodPost, pageURL.Scheme+"://"+pageURL.Host+consoleLoginPath, strings.NewReader("ticket="+url.QueryEscape(opened["ticket"].(string))))
	signIn.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = (&http.Client{Timeout: 10 * time.Second}).Do(signIn)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "localhost:"+strconv.Itoa(closed)) || !strings.Contains(string(body), "0.67.3") {
		t.Fatalf("unreachable older child: %d %q", resp.StatusCode, body)
	}
	if _, err := open(`{"url":"http://10.9.9.9/ui/","ticket":"child-ticket"}`); err == nil {
		t.Fatal("a console address without a port was accepted")
	}
	if _, err := open(`{"url":"http://10.9.9.9:1/ui/","ticket":"child-ticket","relay":"bad token"}`); err == nil {
		t.Fatal("a malformed relay token was accepted")
	}
}

// A machine web page relayed from a parent keeps its portal open while the
// parent's requests run, as a browser connection would.
func TestRelayedMachineWebPageCountsAsInUse(t *testing.T) {
	child, _, _ := newTestController(t, "child-admin-password")
	release := make(chan struct{})
	started := make(chan struct{})
	token, _ := randomSessionValue()
	key := "n1\x00@web:127.0.0.1:8080"
	closed := make(chan struct{}, 1)
	item := &consolePortal{relayToken: token, clients: map[net.Conn]struct{}{}, idleAt: time.Now().Add(machineWebIdle),
		server: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-release })}}
	item.idleTimer = time.AfterFunc(time.Hour, func() { closed <- struct{}{} })
	child.consoles.mu.Lock()
	child.consoles.items[key] = item
	child.consoles.mu.Unlock()
	done := make(chan struct{})
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		child.consoles.serveRelayed(httptest.NewRecorder(), r, token)
		close(done)
	}()
	<-started
	views := child.consoles.machineWebPortals("n1")
	if len(views) != 1 || views[0].Clients != 1 || !views[0].IdleAt.IsZero() {
		t.Fatalf("while in use: %+v", views)
	}
	close(release)
	<-done
	views = child.consoles.machineWebPortals("n1")
	if views[0].Clients != 0 || views[0].IdleAt.IsZero() {
		t.Fatalf("after use: %+v", views)
	}
	item.idleTimer.Stop()
}
