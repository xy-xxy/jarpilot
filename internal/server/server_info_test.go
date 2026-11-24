package server

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestClockOffsetReportsOnlyCertainDifferences(t *testing.T) {
	asked := time.UnixMilli(1_700_000_000_000)
	received := asked.Add(600 * time.Millisecond)
	for name, tc := range map[string]struct {
		stamp int64
		want  int64
	}{
		"in between":          {asked.UnixMilli() + 590, 0},
		"equal to the reply":  {received.UnixMilli(), 0},
		"equal to the call":   {asked.UnixMilli(), 0},
		"agent is ahead":      {received.UnixMilli() + 10_000, 10_000},
		"agent is behind":     {asked.UnixMilli() - 125_000, -125_000},
		"far behind, 1970 ok": {1, 1 - asked.UnixMilli()},
	} {
		t.Run(name, func(t *testing.T) {
			var got struct {
				Offset *int64 `json:"clock_offset_ms"`
				Host   string `json:"hostname"`
				Stamp  int64  `json:"time_ms"`
			}
			out := withClockOffset(json.RawMessage(fmt.Sprintf(`{"hostname":"h","time_ms":%d}`, tc.stamp)), asked, received)
			if err := json.Unmarshal(out, &got); err != nil || got.Offset == nil || *got.Offset != tc.want || got.Host != "h" || got.Stamp != tc.stamp {
				t.Fatalf("%s: %+v %v", out, got, err)
			}
		})
	}
	for _, untouched := range []string{`{"hostname":"old agent"}`, `{"time_ms":0}`, `{"time_ms":-5}`, `[1]`, `not json`, ``} {
		if out := withClockOffset(json.RawMessage(untouched), asked, received); string(out) != untouched {
			t.Fatalf("%q became %q", untouched, out)
		}
	}
}

func TestNodeSysInfoCarriesClockOffset(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Token: "agent-token", UIPassword: "admin-password"}
	hub := NewHub(cfg.Token, paths.NodesFile())
	conn := &agentConn{pending: map[string]chan *proto.Message{}}
	conn.writeFn = func(msg *proto.Message) error {
		conn.pendingMu.Lock()
		ch := conn.pending[msg.ID]
		delete(conn.pending, msg.ID)
		conn.pendingMu.Unlock()
		if ch != nil && msg.Action == proto.ActionSysInfo {
			ch <- &proto.Message{OK: true, Data: json.RawMessage(fmt.Sprintf(`{"cpu_percent":1.5,"time_ms":%d}`, time.Now().Add(time.Hour).UnixMilli()))}
		}
		return nil
	}
	hub.nodes["n"] = &nodeEntry{info: proto.NodeInfo{ID: "n"}, conn: conn}
	r := httptest.NewRequest(http.MethodGet, "/api/nodes/n/sysinfo", nil)
	r.SetBasicAuth("admin", cfg.UIPassword)
	w := httptest.NewRecorder()
	NewHandler(hub, cfg, paths, nil).ServeHTTP(w, r)
	var got struct {
		CPU    float64 `json:"cpu_percent"`
		Offset int64   `json:"clock_offset_ms"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.CPU != 1.5 || got.Offset < 3_590_000 || got.Offset > 3_600_000 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestServerInfoShowsOnlineAccountsToAccountManagersOnly(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "initial-admin-password", Token: "token"}
	accounts, err := openAccounts(paths.UsersFile(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []struct{ name, role string }{{"mgr1", "manager"}, {"dev1", "developer"}, {"read1", "viewer"}} {
		if err := accounts.create(user.name, user.role, user.name+"-password-123"); err != nil {
			t.Fatal(err)
		}
	}
	hub := NewHub("token", paths.NodesFile())
	h := newHandler(hub, cfg, paths, NewDialer(hub, cfg.Token, filepath.Join(paths.Base, "dial.json"), nil), accounts)
	api := h.(*handlerWithConsoles).consoles.api
	info := func(user, password string) map[string]any {
		r := httptest.NewRequest(http.MethodGet, "/api/server/info", nil)
		r.SetBasicAuth(user, password)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got := map[string]any{}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: %d %s", user, w.Code, w.Body.String())
		}
		return got
	}
	for i, user := range []string{"dev1", "dev1", "read1"} {
		w := httptest.NewRecorder()
		if err := api.sessions.issue(w, principal{Username: user}, false); err != nil {
			t.Fatal(i, err)
		}
	}
	for _, login := range [][2]string{{"admin", "initial-admin-password"}, {"mgr1", "mgr1-password-123"}} {
		got := info(login[0], login[1])
		if got["online_users"] != float64(2) || got["online_sessions"] != float64(3) {
			t.Fatalf("%s: %v %v", login[0], got["online_users"], got["online_sessions"])
		}
		if memory, _ := got["process_mem"].(float64); memory < 1<<20 {
			t.Fatalf("process memory: %v", got["process_mem"])
		}
		if _, shown := got["tls_expires_at"]; shown {
			t.Fatal("a plain HTTP server reported a certificate")
		}
	}
	for _, login := range [][2]string{{"dev1", "dev1-password-123"}, {"read1", "read1-password-123"}} {
		got := info(login[0], login[1])
		if _, shown := got["online_users"]; shown {
			t.Fatalf("%s sees who is online: %v", login[0], got)
		}
		if _, shown := got["online_sessions"]; shown {
			t.Fatalf("%s sees who is online: %v", login[0], got)
		}
	}
	expires := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	api.tlsExpires = expires
	stamp, _ := info("admin", "initial-admin-password")["tls_expires_at"].(string)
	if got, err := time.Parse(time.RFC3339, stamp); err != nil || !got.Equal(expires) {
		t.Fatalf("certificate expiry: %q %v", stamp, err)
	}
}

func TestOnlineSessionsFollowRequests(t *testing.T) {
	store := newSessionStore()
	w := httptest.NewRecorder()
	if err := store.issue(w, principal{Username: "a"}, false); err != nil {
		t.Fatal(err)
	}
	if err := store.issue(httptest.NewRecorder(), principal{Username: "b"}, false); err != nil {
		t.Fatal(err)
	}
	age := func(seen, expires time.Duration) {
		for key, item := range store.items {
			item.Seen, item.Expires = time.Now().Add(-seen), time.Now().Add(expires)
			store.items[key] = item
		}
	}
	if users, sessions := store.online(time.Minute); users != 2 || sessions != 2 {
		t.Fatalf("new sessions: %d %d", users, sessions)
	}
	age(time.Hour, time.Hour)
	if users, sessions := store.online(time.Minute); users != 0 || sessions != 0 {
		t.Fatalf("idle sessions count as online: %d %d", users, sessions)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Cookie", strings.Split(w.Header().Get("Set-Cookie"), ";")[0])
	if _, ok := store.lookup(r, nil); !ok {
		t.Fatal("session lost")
	}
	if users, sessions := store.online(time.Minute); users != 1 || sessions != 1 {
		t.Fatalf("a request does not mark its session online: %d %d", users, sessions)
	}
	age(0, -time.Second)
	if users, _ := store.online(time.Minute); users != 0 {
		t.Fatal("expired session counts as online")
	}
}

func TestCertificateExpiryIsTheEarliestOfTheChain(t *testing.T) {
	block, _ := pem.Decode(testAgentCRT(t))
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if got := certificateExpiry(tls.Certificate{Certificate: [][]byte{block.Bytes}}); !got.Equal(leaf.NotAfter) {
		t.Fatalf("expiry %v, want %v", got, leaf.NotAfter)
	}
	if got := certificateExpiry(tls.Certificate{Certificate: [][]byte{[]byte("junk")}}); !got.IsZero() {
		t.Fatalf("junk certificate: %v", got)
	}
}
