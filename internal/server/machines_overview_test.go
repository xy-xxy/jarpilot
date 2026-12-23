package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

// connectSysInfoAgent connects a fake machine whose system information is what
// answer returns; a nil answer never replies. The returned function reports
// how often the machine was asked.
func connectSysInfoAgent(t *testing.T, hub *Hub, id string, answer func() (string, error)) func() int {
	t.Helper()
	var mu sync.Mutex
	asked := 0
	conn := &agentConn{pending: map[string]chan *proto.Message{}, closeFn: func() {}}
	conn.writeFn = func(m *proto.Message) error {
		if m.Action != proto.ActionSysInfo {
			return nil
		}
		mu.Lock()
		asked++
		mu.Unlock()
		if answer == nil {
			return nil
		}
		go func() {
			data, err := answer()
			reply := &proto.Message{Type: proto.TypeResp, ID: m.ID, OK: err == nil, Data: json.RawMessage(data)}
			if err != nil {
				reply.Error = err.Error()
			}
			conn.pendingMu.Lock()
			ch := conn.pending[m.ID]
			delete(conn.pending, m.ID)
			conn.pendingMu.Unlock()
			if ch != nil {
				ch <- reply
			}
		}()
		return nil
	}
	t.Cleanup(hub.registerConn(proto.NodeInfo{ID: id, Name: "host-" + id, OS: "linux", Arch: "amd64"}, conn, "10.0.0.9"))
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return asked
	}
}

func sysInfoAnswer(host string) func() (string, error) {
	return func() (string, error) {
		return fmt.Sprintf(`{"hostname":%q,"os":"linux","arch":"amd64","os_name":"Ubuntu","os_version":"22.04","os_bits":64,"kernel_version":"5.15","num_cpu":8,"cpu_percent":12.5,"cpu_cores":[1,2,3],"load":[0.5,0.4,0.3],
			"mem_total":1000,"mem_used":400,"disk_path":"/agent","disk_total":100,"disk_used":50,"mounts":[{"path":"/data","total":100,"used":90,"available":10,"inode_percent":3}],
			"disk_io":{"device":"vda"},"network_io":{"receive_bps":1},"uptime_sec":3600,"time_ms":%d}`, host, time.Now().Add(time.Hour).UnixMilli()), nil
	}
}

type machinesReply struct {
	Machines  map[string]machineOverviewSysInfo `json:"machines"`
	SampledAt string                            `json:"sampled_at"`
}

func machinesSysInfoOf(t *testing.T, h http.Handler, user, password, query string) (machinesReply, string) {
	t.Helper()
	w := basicRequest(t, h, http.MethodGet, "/api/machines/sysinfo"+query, user, password, nil)
	var reply machinesReply
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Machines == nil {
		t.Fatalf("machines sysinfo: %d %s", w.Code, w.Body.String())
	}
	return reply, w.Body.String()
}

func TestMachinesSysInfoReadsOnlineMachinesTogether(t *testing.T) {
	api, h, _ := newTestController(t, "admin-password-123")
	// Each machine answers only once all have been asked: readings made one
	// after another would never finish.
	const together = 20
	var all sync.WaitGroup
	all.Add(together)
	for i := 0; i < together; i++ {
		name := fmt.Sprintf("m%02d", i)
		connectSysInfoAgent(t, api.hub, name, func() (string, error) {
			all.Done()
			all.Wait()
			return sysInfoAnswer(name)()
		})
	}
	connectSysInfoAgent(t, api.hub, "refuses", func() (string, error) { return "", errors.New("未知操作 sysinfo") })
	connectSysInfoAgent(t, api.hub, "junk", func() (string, error) { return `[1]`, nil })
	connectSysInfoAgent(t, api.hub, "hangs", nil)
	api.hub.mu.Lock()
	api.hub.nodes["offline"] = &nodeEntry{info: proto.NodeInfo{ID: "offline", Name: "offline"}}
	api.hub.mu.Unlock()

	started := time.Now()
	reply, body := machinesSysInfoOf(t, h, "admin", "admin-password-123", "?wait_ms=2500")
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("a machine that does not answer held the list back for %v", took)
	}
	if len(reply.Machines) != together+3 {
		t.Fatalf("%d machines: %s", len(reply.Machines), body)
	}
	if _, listed := reply.Machines["offline"]; listed {
		t.Fatal("an offline machine was read")
	}
	if _, err := time.Parse("2006-01-02 15:04:05", reply.SampledAt); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < together; i++ {
		name := fmt.Sprintf("m%02d", i)
		got := reply.Machines[name]
		if got.Error != "" || got.Hostname != name || got.OSName != "Ubuntu" || got.NumCPU != 8 || got.CPUPercent != 12.5 || len(got.Load) != 3 || got.MemTotal != 1000 || got.MemUsed != 400 || len(got.Mounts) != 1 || got.Mounts[0].Path != "/data" || got.UptimeSec != 3600 {
			t.Fatalf("%s: %+v", name, got)
		}
		if got.ClockOffsetMS == nil || *got.ClockOffsetMS < 3_580_000 || *got.ClockOffsetMS > 3_600_000 {
			t.Fatalf("%s clock offset: %v", name, got.ClockOffsetMS)
		}
	}
	for name, want := range map[string]string{"refuses": "未知操作", "junk": "格式无效", "hangs": "超时"} {
		if got := reply.Machines[name]; !strings.Contains(got.Error, want) || got.CPUPercent != -1 || got.UptimeSec != -1 {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	for _, left := range []string{"cpu_cores", "disk_io", "network_io", "time_ms"} {
		if strings.Contains(body, left) {
			t.Fatalf("the list carries %s", left)
		}
	}
}

func TestMachinesSysInfoFollowsMachineVisibilityAndMenu(t *testing.T) {
	api, h, _ := newTestController(t, "admin-password-123")
	connectSysInfoAgent(t, api.hub, "a", sysInfoAnswer("a"))
	askedB := connectSysInfoAgent(t, api.hub, "b", sysInfoAnswer("b"))
	for _, role := range []roleDefinition{
		{ID: "watcher", Name: "监控", Base: "viewer", Menus: []string{"monitoring"}},
		{ID: "no_monitor", Name: "无监控", Base: "manager", Menus: []string{"dashboard", "machines", "services"}},
	} {
		if err := api.accounts.saveRole(role); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"viewer", "developer", "operator", "watcher", "no_monitor"} {
		if err := api.accounts.create("u-"+role, role, "user-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := api.accounts.setNodeAccess("u-"+role, false, []string{"a"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"viewer", "developer", "operator", "watcher"} {
		reply, body := machinesSysInfoOf(t, h, "u-"+role, "user-password-123", "")
		if len(reply.Machines) != 1 || reply.Machines["a"].Hostname != "a" {
			t.Fatalf("%s sees %s", role, body)
		}
	}
	if askedB() != 0 {
		t.Fatal("a machine the account may not view was read")
	}
	if w := basicRequest(t, h, http.MethodGet, "/api/machines/sysinfo", "u-no_monitor", "user-password-123", nil); w.Code != http.StatusForbidden {
		t.Fatalf("without the monitoring menu: %d %s", w.Code, w.Body.String())
	}
	if err := api.accounts.setNodeAccess("u-viewer", false, nil); err != nil {
		t.Fatal(err)
	}
	if reply, body := machinesSysInfoOf(t, h, "u-viewer", "user-password-123", ""); len(reply.Machines) != 0 || !strings.Contains(body, `"machines":{}`) {
		t.Fatalf("an account without machines sees %s", body)
	}
	if w := basicRequest(t, h, http.MethodPost, "/api/machines/sysinfo", "admin", "admin-password-123", []byte(`{}`)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d %s", w.Code, w.Body.String())
	}
	if w := basicRequest(t, h, http.MethodPost, "/api/machines/sysinfo", "u-operator", "user-password-123", []byte(`{}`)); w.Code != http.StatusForbidden && w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("operator POST: %d %s", w.Code, w.Body.String())
	}
	r := httptest.NewRequest(http.MethodGet, "/api/machines/sysinfo", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", w.Code)
	}
}

// machinesChild is a controller listed as a child, with a record of what it
// was asked.
type machinesChild struct {
	api     *apiServer
	handler http.Handler
	srv     *httptest.Server
	old     bool // answers like a controller before 0.68.5

	mu    sync.Mutex
	paths []string
}

func (c *machinesChild) count(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, path := range c.paths {
		if strings.HasPrefix(path, prefix) {
			n++
		}
	}
	return n
}

func newMachinesChild(t *testing.T, password string) *machinesChild {
	t.Helper()
	api, handler, _ := newTestController(t, password)
	c := &machinesChild{api: api, handler: handler}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.paths = append(c.paths, r.URL.RequestURI())
		c.mu.Unlock()
		if c.old && r.URL.Path == "/api/machines/sysinfo" {
			http.NotFound(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

// listChild adds child to parent and reads its machines once. No poller runs,
// so that nothing changes behind the test.
func listChild(t *testing.T, parent *apiServer, child *machinesChild, username, password string) string {
	t.Helper()
	view, err := parent.children.upsert(context.Background(), childServerInput{Name: "下级", URL: child.srv.URL, Username: username, Password: &password})
	if err != nil {
		t.Fatal(err)
	}
	parent.children.refresh(context.Background(), parent.children.get(view.ID))
	if !parent.children.online(view.ID) {
		t.Fatal("child is not online")
	}
	return view.ID
}

func TestMachinesSysInfoReadsChildControllers(t *testing.T) {
	const childPassword, parentPassword = "child-admin-password", "parent-admin-password"
	for _, old := range []bool{false, true} {
		t.Run(fmt.Sprintf("old=%v", old), func(t *testing.T) {
			child := newMachinesChild(t, childPassword)
			child.old = old
			connectSysInfoAgent(t, child.api.hub, "n1", sysInfoAnswer("one"))
			askedHidden := connectSysInfoAgent(t, child.api.hub, "n2", sysInfoAnswer("two"))
			release := make(chan struct{})
			connectSysInfoAgent(t, child.api.hub, "n3", func() (string, error) { <-release; return sysInfoAnswer("three")() })
			child.api.hub.mu.Lock()
			child.api.hub.nodes["n4"] = &nodeEntry{info: proto.NodeInfo{ID: "n4", Name: "offline"}}
			child.api.hub.mu.Unlock()
			parent, h, _ := newTestController(t, parentPassword)
			connectSysInfoAgent(t, parent.hub, "local", sysInfoAnswer("local"))
			id := listChild(t, parent, child, "admin", childPassword)
			full := func(node string) string { return id + childNodeSeparator + node }

			// The machine that hangs costs its own reading only.
			reply, body := machinesSysInfoOf(t, h, "admin", parentPassword, "?wait_ms=3000")
			close(release)
			if len(reply.Machines) != 4 || reply.Machines["local"].Hostname != "local" || reply.Machines[full("n1")].Hostname != "one" || reply.Machines[full("n2")].Hostname != "two" {
				t.Fatalf("readings: %s", body)
			}
			if got := reply.Machines[full("n1")]; got.ClockOffsetMS == nil || got.Error != "" || len(got.Mounts) != 1 {
				t.Fatalf("child reading: %+v", got)
			}
			if got := reply.Machines[full("n3")]; !strings.Contains(got.Error, "超时") {
				t.Fatalf("machine that hangs: %+v", got)
			}
			batch, single := child.count("/api/machines/sysinfo"), child.count("/api/nodes/")
			if batch != 1 || !old && single != 0 || old && single != 3 {
				t.Fatalf("child was asked %d + %d times: %v", batch, single, child.paths)
			}

			// What this account may view is decided here, not by the child.
			if err := parent.accounts.create("ops1", "operator", "operator-password-123"); err != nil {
				t.Fatal(err)
			}
			if err := parent.accounts.setNodeAccess("ops1", false, []string{full("n1")}); err != nil {
				t.Fatal(err)
			}
			before := askedHidden()
			reply, body = machinesSysInfoOf(t, h, "ops1", "operator-password-123", "")
			if len(reply.Machines) != 1 || reply.Machines[full("n1")].Hostname != "one" {
				t.Fatalf("scoped account sees %s", body)
			}
			if old && askedHidden() != before {
				t.Fatal("a hidden child machine was asked one by one")
			}

			// A child that has just gone away leaves the local machines alone.
			child.srv.Close()
			reply, body = machinesSysInfoOf(t, h, "admin", parentPassword, "")
			if reply.Machines["local"].Hostname != "local" || len(reply.Machines) != 4 || reply.Machines[full("n1")].Error == "" {
				t.Fatalf("with the child gone: %s", body)
			}
		})
	}
}

func TestMachinesSysInfoReportsChildAccountWithoutMonitoring(t *testing.T) {
	child := newMachinesChild(t, "child-admin-password")
	connectSysInfoAgent(t, child.api.hub, "n1", sysInfoAnswer("one"))
	if err := child.api.accounts.saveRole(roleDefinition{ID: "no_monitor", Name: "无监控", Base: "manager", Menus: []string{"machines"}}); err != nil {
		t.Fatal(err)
	}
	if err := child.api.accounts.create("link", "no_monitor", "link-password-1234"); err != nil {
		t.Fatal(err)
	}
	if err := child.api.accounts.setNodeAccess("link", true, nil); err != nil {
		t.Fatal(err)
	}
	parent, h, _ := newTestController(t, "parent-admin-password")
	id := listChild(t, parent, child, "link", "link-password-1234")
	reply, body := machinesSysInfoOf(t, h, "admin", "parent-admin-password", "")
	if got := reply.Machines[id+childNodeSeparator+"n1"]; len(reply.Machines) != 1 || !strings.Contains(got.Error, "无权") {
		t.Fatalf("child without the menu: %s", body)
	}
}

// Two controllers may list each other; a reading must not go round in circles.
func TestMachinesSysInfoOfControllersListingEachOther(t *testing.T) {
	const password = "both-admin-password"
	a, b := newMachinesChild(t, password), newMachinesChild(t, password)
	connectSysInfoAgent(t, a.api.hub, "a1", sysInfoAnswer("a1"))
	connectSysInfoAgent(t, b.api.hub, "b1", sysInfoAnswer("b1"))
	bInA := listChild(t, a.api, b, "admin", password)
	aInB := listChild(t, b.api, a, "admin", password)
	a.api.children.refresh(context.Background(), a.api.children.get(bInA)) // now lists its own machine through b
	reply, body := machinesSysInfoOf(t, a.handler, "admin", password, "")
	if len(reply.Machines) != 2 || reply.Machines["a1"].Hostname != "a1" || reply.Machines[bInA+childNodeSeparator+"b1"].Hostname != "b1" {
		t.Fatalf("readings: %s", body)
	}
	if asked := a.count("/api/machines/sysinfo"); asked != 0 {
		t.Fatalf("the child asked back %d times", asked)
	}
	if asked := b.count("/api/machines/sysinfo"); asked != 1 {
		t.Fatalf("the child was asked %d times", asked)
	}
	if reply, body := machinesSysInfoOf(t, b.handler, "admin", password, ""); len(reply.Machines) != 2 || reply.Machines[aInB+childNodeSeparator+"a1"].Hostname != "a1" {
		t.Fatalf("readings from the other side: %s", body)
	}
}
