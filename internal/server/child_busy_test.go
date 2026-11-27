package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// On a slow line a transfer through the parent fills the line, and reading
// the child's list runs out of time although the child is fine. That must not
// show every machine of the child offline.
func TestChildBusyLineKeepsMachinesOnline(t *testing.T) {
	child := newChildFixture(t)
	var stall, refuse atomic.Bool
	inner := child.srv.Config.Handler
	line := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/nodes" {
			if refuse.Load() {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			if stall.Load() {
				<-r.Context().Done() // the reply never makes it through in time
				return
			}
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(line.Close)

	// The children are not started, so only this test reads the lists and it
	// can change the read timeout and the busy window between reads: a short
	// timeout for reads that stall, the normal one for reads that must succeed
	// (slow under -race).
	parent, handler, _ := newTestController(t, "parent-admin-password")
	m := parent.children
	var target *childState
	read := func(stalled bool) {
		m.pollTimeout = 0
		if stalled {
			m.pollTimeout = 100 * time.Millisecond
		}
		m.refresh(context.Background(), target)
	}
	add, _ := json.Marshal(map[string]string{"name": "远端", "url": line.URL, "username": "admin", "password": "child-admin-password"})
	w := basicRequest(t, handler, http.MethodPost, "/api/children", "admin", "parent-admin-password", add)
	if w.Code != http.StatusOK {
		t.Fatalf("add child: %d %s", w.Code, w.Body.String())
	}
	var view childServerView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	target = m.get(view.ID)
	machinesOnline := func() bool {
		w := basicRequest(t, handler, http.MethodGet, "/api/nodes", "admin", "parent-admin-password", nil)
		var nodes []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &nodes); err != nil || len(nodes) != 2 {
			t.Fatalf("parent nodes: %d %s", w.Code, w.Body.String())
		}
		for _, node := range nodes {
			if node["online"] != true {
				return false
			}
		}
		return true
	}
	read(false)
	if !machinesOnline() {
		t.Fatal("child machines not online before the test")
	}

	stall.Store(true)
	m.busyWindow = time.Minute // the good read was just now
	read(true)
	if !machinesOnline() {
		t.Fatal("one read that ran out of time right after a good one showed the child's machines offline")
	}

	m.busyWindow = time.Nanosecond // from here on the good read is long ago
	done := target.transfer()
	read(true)
	if !machinesOnline() {
		t.Fatal("a transfer to the child that fills the line showed its machines offline")
	}
	done()
	read(true)
	if machinesOnline() || m.online(view.ID) {
		t.Fatal("a child that stopped answering, with no transfer running, still shows online")
	}

	stall.Store(false)
	read(false)
	if !machinesOnline() {
		t.Fatal("child machines did not come back once the child answered")
	}

	refuse.Store(true)
	read(false)
	if m.online(view.ID) {
		t.Fatal("an error the child answered with was not reported at once")
	}
}

func TestChildTimedOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:1/", nil)
	_, err := http.DefaultClient.Do(req)
	if err == nil || !childTimedOut(err) {
		t.Fatalf("expired request = %v, want a timeout", err)
	}
	if childTimedOut(context.Canceled) || childTimedOut(errChildAuth) {
		t.Fatal("cancel or refusal counted as a timeout")
	}
}
