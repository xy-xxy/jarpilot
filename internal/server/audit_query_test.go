package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

const (
	auditTestLocal = "0123456789ab"
	auditTestOther = "ba9876543210"
	auditTestChild = "a1b2c3d4~c1"
)

type auditSearchFixture struct {
	t     *testing.T
	api   *apiServer
	h     http.Handler
	clock time.Time
}

// newAuditSearchFixture is a Server on 2026-12-23 with two machines of its own
// and one of a child Server.
func newAuditSearchFixture(t *testing.T) *auditSearchFixture {
	t.Helper()
	api, h, _ := newTestController(t, "admin-password-123")
	f := &auditSearchFixture{t: t, api: api, h: h, clock: time.Date(2026, 12, 23, 10, 0, 0, 0, time.Local)}
	api.audit.now = func() time.Time { return f.clock }
	api.hub.nodes[auditTestLocal] = &nodeEntry{info: proto.NodeInfo{ID: auditTestLocal, Name: "10-91-142-20"}, label: "智能体-应用77"}
	api.hub.nodes[auditTestOther] = &nodeEntry{info: proto.NodeInfo{ID: auditTestOther, Name: "db-host"}}
	api.children.items["a1b2c3d4"] = &childState{cfg: childServerConfig{ID: "a1b2c3d4", Name: "上海"}, online: true, nodes: []map[string]json.RawMessage{
		{"id": json.RawMessage(`"c1"`), "name": json.RawMessage(`"sh-app-01"`), "label": json.RawMessage(`"上海应用"`)},
	}}
	api.children.order = []string{"a1b2c3d4"}
	return f
}

// record writes entries, given in the order they were written, into the files
// of their days. Days past the kept ones are archived when the record is next
// used, as on a running Server.
func (f *auditSearchFixture) record(entries ...AuditEntry) {
	f.t.Helper()
	for _, e := range entries {
		data, err := json.Marshal(e)
		if err != nil {
			f.t.Fatal(err)
		}
		f.line(e.Time[:10], string(data))
	}
}

func (f *auditSearchFixture) line(day, line string) {
	f.t.Helper()
	if err := f.api.audit.appendLocked(day, [][]byte{[]byte(line)}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *auditSearchFixture) get(who principal, query string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/api/audit?"+query, nil)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalContextKey{}, who)))
	return w
}

func (f *auditSearchFixture) search(who principal, query string) auditSearchResult {
	f.t.Helper()
	w := f.get(who, query)
	var result auditSearchResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.Full || result.Entries == nil {
		f.t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
	}
	return result
}

func (f *auditSearchFixture) wantPaths(who principal, query string, want ...string) auditSearchResult {
	f.t.Helper()
	result := f.search(who, query)
	if got := auditPaths(result.Entries); strings.Join(got, " ") != strings.Join(want, " ") || result.Total != len(want) || result.Truncated {
		f.t.Errorf("%s: total %d truncated %v %v, want %v", query, result.Total, result.Truncated, got, want)
	}
	return result
}

var auditAdmin = principal{Username: "admin", Role: "admin", RoleID: "admin"}

func auditPost(at, path string) AuditEntry {
	return AuditEntry{Time: at, Role: "admin", Username: "admin", IP: "10.0.0.7", Method: http.MethodPost, Path: path, Status: http.StatusOK}
}

// A search reads the daily files and every monthly zip, newest first; the
// latest entries alone still come from the daily files.
func TestAuditSearchReadsDaysAndArchives(t *testing.T) {
	f := newAuditSearchFixture(t)
	dir := f.api.audit.dir
	f.record(auditPost("2025-12-31 08:00:00", "/api/2025"), auditPost("2026-10-05 08:00:00", "/api/oct-a"), auditPost("2026-10-05 09:00:00", "/api/oct-b"),
		auditPost("2026-11-10 08:00:00", "/api/nov"), auditPost("2026-12-22 23:59:59", "/api/yesterday"), auditPost("2026-12-23 08:00:00", "/api/today-a"), auditPost("2026-12-23 08:00:00", "/api/today-b"))
	f.line("2026-10-05", "not json")
	f.line("2026-12-23", `{"time":"2026-12-23 09:00:00","path":`)
	f.line("2026-12-23", `{"path":"/api/no-time"}`)

	recent := f.get(auditAdmin, "n=100")
	var plain map[string]json.RawMessage
	var latest []AuditEntry
	if recent.Code != http.StatusOK || json.Unmarshal(recent.Body.Bytes(), &plain) != nil || len(plain) != 1 || json.Unmarshal(plain["entries"], &latest) != nil {
		t.Fatalf("latest entries: %d %s", recent.Code, recent.Body.String())
	}
	if got := auditPaths(latest); !reflect.DeepEqual(got, []string{"/api/today-b", "/api/today-a", "/api/yesterday"}) {
		t.Fatalf("latest entries reach into the zips, or are out of order: %v", got)
	}
	for _, query := range []string{"", "n=100&limit=1", "all=0", "q=+&from=&to="} {
		if body := f.get(auditAdmin, query).Body.String(); strings.Contains(body, `"full"`) || strings.Contains(body, "/api/nov") {
			t.Errorf("%q searched everything: %s", query, body)
		}
	}
	for _, name := range []string{"audit-2025-12.zip", "audit-2026-10.zip", "audit-2026-11.zip"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("not archived: %v", err)
		}
	}

	everything := []string{"/api/today-b", "/api/today-a", "/api/yesterday", "/api/nov", "/api/oct-b", "/api/oct-a", "/api/2025"}
	for _, query := range []string{"all=1", "all=true", "q=10.0.0.7"} {
		if got := f.wantPaths(auditAdmin, query, everything...); got.ScannedDays != 5 || got.Limit != 2000 {
			t.Errorf("%s: %d days, limit %d", query, got.ScannedDays, got.Limit)
		}
	}
	if body := f.get(auditAdmin, "q=nothing-like-it").Body.String(); !strings.Contains(body, `"entries":[]`) || !strings.Contains(body, `"total":0`) || !strings.Contains(body, `"scanned_days":5`) {
		t.Errorf("no match: %s", body)
	}

	// The daily file counts when a zip holds the day too. A broken zip, a
	// directory by such a name and what else a zip may hold are passed over.
	f.record(auditPost("2026-11-10 07:00:00", "/api/nov-kept"))
	for name, data := range map[string]string{"audit-2026-08.zip": "not a zip", "audit-2026-13.zip": "", "notes.txt": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "audit-2026-07.zip"), 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(dir, "audit-2026-09.zip"))
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(file)
	for _, name := range []string{"../audit-2026-09-01.log", "x/audit-2026-09-02.log", `x\audit-2026-09-03.log`, "audit-latest.log", "audit-2026-09-04.log"} {
		item, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(item, `{"time":"2026-09-04 08:00:00","path":%q}`+"\n", "/api/from-"+name)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "outside.log")
		if err := os.WriteFile(outside, []byte(`{"time":"2026-12-20 08:00:00","path":"/api/outside"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "audit-2026-12-20.log")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "audit-2026-10.zip"), filepath.Join(dir, "audit-2026-06.zip")); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.wantPaths(auditAdmin, "all=1", "/api/today-b", "/api/today-a", "/api/yesterday", "/api/nov-kept", "/api/oct-b", "/api/oct-a", "/api/from-audit-2026-09-04.log", "/api/2025"); got.ScannedDays != 6 {
		t.Errorf("%d days", got.ScannedDays)
	}
}

// Times are this machine's; a minute or a day given as the end is included
// whole, and only the days asked for are read.
func TestAuditSearchBetweenTimes(t *testing.T) {
	f := newAuditSearchFixture(t)
	f.record(auditPost("2026-10-31 23:59:59", "/oct"), auditPost("2026-11-01 00:00:00", "/nov"), auditPost("2026-12-21 23:59:59", "/21"), auditPost("2026-12-22 00:00:00", "/22-a"),
		auditPost("2026-12-22 10:30:00", "/22-b"), auditPost("2026-12-22 10:30:59", "/22-c"), auditPost("2026-12-22 10:31:00", "/22-d"), auditPost("2026-12-22 23:59:59", "/22-e"), auditPost("2026-12-23 00:00:00", "/23"))
	for _, tc := range []struct {
		query, want string
		days        int
	}{
		{"from=2026-12-22&to=2026-12-22", "/22-e /22-d /22-c /22-b /22-a", 1},
		{"from=2026-12-22T10:30&to=2026-12-22T10:30", "/22-c /22-b", 1},
		{"from=2026-12-22+10:30&to=2026-12-22+10:30", "/22-c /22-b", 1},
		{"from=2026-12-22T10:30:01&to=2026-12-22+10:31:00", "/22-d /22-c", 1},
		{"from=2026-12-22+10:30:59&to=2026-12-22T10:30:59", "/22-c", 1},
		{"from=2026-12-23", "/23", 1},
		{"to=2026-11-01", "/nov /oct", 2},
		{"to=2026-10-31T23:59", "/oct", 1},
		{"from=2026-10-31&to=2026-11-01T00:00", "/nov /oct", 2},
		{"from=2026-12-21T23:59:59&to=2026-12-22T00:00:00&q=22", "/22-a", 2},
		{"from=2027-01-01", "", 0},
		{"from=0001-01-01&to=9999-12-31", "/23 /22-e /22-d /22-c /22-b /22-a /21 /nov /oct", 5},
	} {
		if got := f.wantPaths(auditAdmin, tc.query, strings.Fields(tc.want)...); got.ScannedDays != tc.days {
			t.Errorf("%s: read %d days, want %d", tc.query, got.ScannedDays, tc.days)
		}
	}
	for query, want := range map[string]string{
		"from=2026-12-22T10:31&to=2026-12-22T10:30": "开始时间不能晚于结束时间",
		"from=2026-12-23&to=2026-12-22":             "开始时间不能晚于结束时间",
		"from=yesterday":                            "开始时间格式无效",
		"from=2026-02-30":                           "开始时间格式无效",
		"from=2026-12-22T25:00":                     "开始时间格式无效",
		"from=2026-12":                              "开始时间格式无效",
		"to=2026-12-22T10":                          "结束时间格式无效",
		"to=2026-12-22+10:61&q=x":                   "结束时间格式无效",
		"to=12/22/2026":                             "结束时间格式无效",
	} {
		if w := f.get(auditAdmin, query); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", query, w.Code, w.Body.String())
		}
	}
}

// What the page shows of an entry finds it: the machine by any of its names,
// the operation in words, the account, address, token and result and, for the
// super administrator, commands and what requests carried.
func TestAuditSearchByKeyword(t *testing.T) {
	f := newAuditSearchFixture(t)
	node, child := "/api/nodes/"+auditTestLocal, "/api/nodes/"+auditTestChild
	with := func(e AuditEntry, change func(*AuditEntry)) AuditEntry { change(&e); return e }
	f.record(
		auditPost("2026-10-01 08:00:00", node+"/web-proxy"),
		with(auditPost("2026-10-02 08:00:00", child+"/services/order/restart"), func(e *AuditEntry) { e.Username, e.Role, e.IP = "ops-li", "manager", "192.0.2.55" }),
		with(auditPost("2026-12-22 08:00:00", node+"/services"), func(e *AuditEntry) {
			e.Method, e.Tool, e.Via, e.Status = "MCP", "列出机器上的服务", "MCP · 于亮", http.StatusForbidden
		}),
		with(auditPost("2026-12-22 08:01:00", node+"/terminal"), func(e *AuditEntry) {
			e.Command, e.Exit, e.Request = "systemctl status nginx", &auditExit{Code: 2}, json.RawMessage(`{"timeout_seconds":60}`)
		}),
		with(auditPost("2026-12-22 08:02:00", "/api/nodes/"+auditTestOther+"/db/main/query"), func(e *AuditEntry) {
			e.Status, e.Command, e.Result = http.StatusBadGateway, "SELECT * FROM orders WHERE a<b", "失败：Table 'app.orders' doesn't exist"
		}),
		with(auditPost("2026-12-22 08:03:00", node+"/services/app/jar"), func(e *AuditEntry) {
			e.Query, e.Request = "restart=1", json.RawMessage(`{"note":"<修复> & 上线","tag":"v9"}`)
		}),
		with(auditPost("2026-12-22 08:04:00", node+"/terminal/start"), func(e *AuditEntry) { e.CommandID, e.Command = "run1", "sleep 600" }),
		with(auditPost("2026-12-22 08:05:00", node+"/terminal"), func(e *AuditEntry) { e.Exit = &auditExit{Code: -1, TimedOut: true} }),
		with(auditPost("2026-12-22 08:06:00", node+"/terminal"), func(e *AuditEntry) { e.Exit = &auditExit{Code: -1, Stopped: true} }),
		with(auditPost("2026-12-22 08:07:00", node+"/terminal"), func(e *AuditEntry) { e.Exit = &auditExit{Code: -1, Unknown: "机器一直未连接"} }),
		auditPost("2026-12-22 08:08:00", "/api/nodes/feedfacecafe/services/app/stop"),
		with(auditPost("2026-12-22 08:09:00", "/api/users/li%20si"), func(e *AuditEntry) { e.Method = http.MethodDelete }),
	)
	names := map[string]string{"proxy": "2026-10-01 08:00:00", "restart": "2026-10-02 08:00:00", "mcp": "2026-12-22 08:00:00", "exec": "2026-12-22 08:01:00", "sql": "2026-12-22 08:02:00", "jar": "2026-12-22 08:03:00",
		"running": "2026-12-22 08:04:00", "timeout": "2026-12-22 08:05:00", "stopped": "2026-12-22 08:06:00", "unknown": "2026-12-22 08:07:00", "gone": "2026-12-22 08:08:00", "user": "2026-12-22 08:09:00"}
	for _, tc := range []struct{ q, want string }{
		{"智能体-应用77", "unknown stopped timeout running jar exec mcp proxy"},
		{"10-91-142-20", "unknown stopped timeout running jar exec mcp proxy"},
		{auditTestLocal, "unknown stopped timeout running jar exec mcp proxy"},
		{"上海应用", "restart"}, {"SH-APP-01", "restart"}, {auditTestChild, "restart"}, {"[上海应用] 重启服务 order", "restart"},
		{"db-host", "sql"}, {"[feedfa]", "gone"}, {"FEEDFACECAFE", "gone"},
		{"开启机器网页代理", "proxy"}, {"执行终端命令", "unknown stopped timeout running exec"}, {"执行数据库命令（main）", "sql"}, {"更新jar → app", "jar"}, {"删除账号 li si", "user"},
		{"列出机器上的服务", "mcp"}, {"列出机器上的服务（services）", "mcp"},
		{"2026-10-02", "restart"}, {"2026-12-22 08:03", "jar"},
		{"OPS-LI", "restart"}, {"ops-li（manager）", "restart"}, {"192.0.2.55", "restart"},
		{"mcp", "mcp"}, {"MCP · 于亮", "mcp"},
		{"退出码 2", "exec"}, {"超时", "timeout"}, {"已中断", "stopped"}, {"结果未知", "unknown"}, {"机器一直未连接", "unknown"}, {"已开始", "running"},
		{"HTTP 502", "sql"}, {"HTTP 403", "mcp"}, {"失败（HTTP", "sql mcp"}, {"HTTP 200", "user gone jar restart proxy"},
		{"systemctl status", "exec"}, {"from orders", "sql"}, {"a<b", "sql"}, {"doesn't exist", "sql"}, {"restart=1", "jar"}, {`"timeout_seconds":60`, "exec"}, {"<修复> & 上线", "jar"},
		{"  sleep 600  ", "running"}, {"systemctl  status", ""}, {"没有这样的记录", ""}, {"run1", ""},
	} {
		var want []string
		for _, name := range strings.Fields(tc.want) {
			want = append(want, names[name])
		}
		result := f.search(auditAdmin, "q="+url.QueryEscape(tc.q))
		var got []string
		for _, e := range result.Entries {
			got = append(got, e.Time)
		}
		if !reflect.DeepEqual(got, want) || result.Total != len(want) {
			t.Errorf("%q: total %d %v, want %v", tc.q, result.Total, got, want)
		}
	}
	if got := f.search(auditAdmin, "from=2026-10-02&to=2026-10-31&q="+url.QueryEscape("服务")); got.Total != 1 || got.Entries[0].Time != names["restart"] {
		t.Errorf("times and a keyword together: %+v", got)
	}
}

// A streamed command is one entry with how it ended, across midnight and past
// the end of the times asked for; one still running has no end.
func TestAuditSearchJoinsCommandsWithTheirEnd(t *testing.T) {
	f := newAuditSearchFixture(t)
	node := "/api/nodes/" + auditTestLocal
	start := func(at, id, command string) AuditEntry {
		e := auditPost(at, node+"/terminal/start")
		e.CommandID, e.Command, e.DurationMs = id, command, 3
		return e
	}
	end := func(at, id, command string, code int) AuditEntry {
		e := auditPost(at, node+"/terminal/"+id)
		e.Method, e.CommandID, e.Command, e.DurationMs, e.Exit = "END", id, command, 1500, &auditExit{Code: code}
		return e
	}
	batch := func(at, method, action, result string) AuditEntry {
		e := auditPost(at, node+"/system-packages/"+action)
		e.Method, e.CommandID, e.Result = method, "batch1", result
		return e
	}
	earlier := func(e AuditEntry) AuditEntry { e.CommandID = ""; return e }
	refused := start("2026-11-05 08:00:03", "", "uptime")
	refused.Status = http.StatusForbidden
	installed := batch("2026-12-10 00:10:00", "END", "install", "安装成功，实际变更 2 个包")
	installed.Exit, installed.DurationMs = &auditExit{}, 900000
	f.record(
		// Recorded before starts carried the id; the second run is refused.
		earlier(start("2026-11-05 08:00:00", "", "uptime")), earlier(end("2026-11-05 08:00:02", "old", "uptime", 7)), refused,
		// Between two days of a zip, and from the last archived day to a daily file.
		start("2026-10-30 23:59:55", "zip", "tail -f a"), end("2026-10-31 00:00:05", "zip", "tail -f a", 3),
		start("2026-11-23 23:59:55", "both", "tail -f b"), end("2026-11-24 00:00:05", "both", "tail -f b", 4),
		// The preflight and a cancellation carry the id of the batch too.
		batch("2026-12-09 23:50:00", "POST", "preflight", "预检共 2 个包"), batch("2026-12-09 23:55:00", "POST", "install", "新装 2 个、升级 0 个"), batch("2026-12-09 23:56:00", "POST", "cancel", ""), installed,
		start("2026-12-22 10:00:00", "slow", "sleep 9"), start("2026-12-22 10:00:30", "running", "sleep 600"), end("2026-12-22 10:05:00", "slow", "sleep 9", 5),
		// So short that its end was written first.
		end("2026-12-22 11:00:00", "short", "true", 0), start("2026-12-22 11:00:00", "short", "true"),
		// Its start is not recorded.
		end("2026-12-22 12:00:00", "lost", "uptime", 9),
	)
	check := func(query string, want ...string) {
		t.Helper()
		result := f.search(auditAdmin, query)
		var got []string
		for _, e := range result.Entries {
			text := e.Time[5:] + " " + auditOutcome(e)
			if e.EndTime != "" {
				text += " " + e.EndTime[5:]
			}
			got = append(got, text)
			if e.Method == "END" {
				t.Errorf("%s: an end by itself: %+v", query, e)
			}
		}
		if !reflect.DeepEqual(got, want) || result.Total != len(want) {
			t.Errorf("%s: total %d\n got %q\nwant %q", query, result.Total, got, want)
		}
	}
	check("all=1", "12-22 11:00:00 退出码 0 12-22 11:00:00", "12-22 10:00:30 已开始", "12-22 10:00:00 退出码 5 12-22 10:05:00",
		"12-09 23:56:00 完成（HTTP 200）", "12-09 23:55:00 退出码 0 12-10 00:10:00", "12-09 23:50:00 完成（HTTP 200）",
		"11-23 23:59:55 退出码 4 11-24 00:00:05", "11-05 08:00:03 失败（HTTP 403）", "11-05 08:00:00 退出码 7 11-05 08:00:02", "10-30 23:59:55 退出码 3 10-31 00:00:05")
	check("from=2026-12-22T10:00&to=2026-12-22T10:00", "12-22 10:00:30 已开始", "12-22 10:00:00 退出码 5 12-22 10:05:00")
	check("to=2026-10-30", "10-30 23:59:55 退出码 3 10-31 00:00:05")
	check("from=2026-11-23T23:59&to=2026-11-23T23:59:55", "11-23 23:59:55 退出码 4 11-24 00:00:05")
	check("from=2026-11-24&to=2026-11-24")
	check("from=2026-10-31&to=2026-10-31")
	check("q="+url.QueryEscape("退出码 4"), "11-23 23:59:55 退出码 4 11-24 00:00:05")
	check("q="+url.QueryEscape("实际变更 2 个包"), "12-09 23:55:00 退出码 0 12-10 00:10:00")
	check("q=" + url.QueryEscape("终端命令结束"))

	if got := f.search(auditAdmin, "to=2026-10-30"); got.ScannedDays != 1 {
		t.Errorf("the day read for ends counts: %d", got.ScannedDays)
	}
	raw := f.get(auditAdmin, "from=2026-12-22&q="+url.QueryEscape("sleep 9")).Body.String()
	if !strings.Contains(raw, `"exit":{"code":5}`) || !strings.Contains(raw, `"duration_ms":1500`) || !strings.Contains(raw, `"end_time":"2026-12-22 10:05:00"`) || !strings.Contains(raw, `"command_id":"slow"`) {
		t.Errorf("joined entry: %s", raw)
	}
	if raw := f.get(auditAdmin, "q="+url.QueryEscape("sleep 600")).Body.String(); strings.Contains(raw, `"exit"`) || strings.Contains(raw, "end_time") {
		t.Errorf("running command: %s", raw)
	}
	if got := f.search(auditAdmin, "q="+url.QueryEscape("实际变更")).Entries[0].Result; got != "新装 2 个、升级 0 个；安装成功，实际变更 2 个包" {
		t.Errorf("result of an installation: %s", got)
	}
}

// Before starts carried the command's id, a start takes the end nearest after
// it: a later one whose own start is missing is not its end.
func TestAuditSearchJoinsEarlierCommandsWithTheNearestEnd(t *testing.T) {
	f := newAuditSearchFixture(t)
	node := "/api/nodes/" + auditTestLocal
	start := func(at string) AuditEntry {
		e := auditPost(at, node+"/terminal/start")
		e.Command = "uptime"
		return e
	}
	end := func(at string, code int) AuditEntry {
		e := auditPost(at, node+"/terminal/old")
		e.Method, e.Command, e.DurationMs, e.Exit = "END", "uptime", int64(code)*1000, &auditExit{Code: code}
		return e
	}
	f.record(
		// In a zip, and in a daily file: the last end is a stray one.
		start("2026-10-05 08:00:00"), end("2026-10-05 08:00:02", 1), end("2026-10-05 08:05:02", 2),
		start("2026-12-22 08:00:00"), end("2026-12-22 08:00:02", 3), end("2026-12-22 08:05:02", 4),
		// One after the other, and one within the other.
		start("2026-12-20 08:00:00"), end("2026-12-20 08:00:02", 5), start("2026-12-20 08:01:00"), end("2026-12-20 08:01:02", 6),
		start("2026-12-20 09:00:00"), start("2026-12-20 09:00:01"), end("2026-12-20 09:00:02", 7), end("2026-12-20 09:00:09", 8),
		// A stray end is given up two days on, while one after midnight counts.
		start("2026-12-15 08:00:00"), start("2026-12-16 23:59:59"), end("2026-12-17 00:00:03", 9), end("2026-12-17 08:00:00", 10),
	)
	want := []string{
		"12-22 08:00:00 3 12-22 08:00:02",
		"12-20 09:00:01 7 12-20 09:00:02", "12-20 09:00:00 8 12-20 09:00:09",
		"12-20 08:01:00 6 12-20 08:01:02", "12-20 08:00:00 5 12-20 08:00:02",
		"12-16 23:59:59 9 12-17 00:00:03", "12-15 08:00:00",
		"10-05 08:00:00 1 10-05 08:00:02",
	}
	var got []string
	for _, e := range f.search(auditAdmin, "all=1").Entries {
		text := e.Time[5:]
		if e.Exit != nil {
			text += fmt.Sprintf(" %d %s", e.Exit.Code, e.EndTime[5:])
			if e.DurationMs != int64(e.Exit.Code)*1000 {
				t.Errorf("%s: another command's duration: %d", text, e.DurationMs)
			}
		}
		got = append(got, text)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}

// Only what gets an end later is under way: a streamed command and an
// installation. The preflight and the cancellation of a batch carry its id
// too, but were done with their request, also for an account from which their
// result is kept.
func TestAuditSearchTellsStartedFromDone(t *testing.T) {
	f := newAuditSearchFixture(t)
	if err := f.api.accounts.create("manager1", "manager", "test-password-123"); err != nil {
		t.Fatal(err)
	}
	if err := f.api.accounts.setNodeAccess("manager1", true, nil); err != nil {
		t.Fatal(err)
	}
	manager := principal{Username: "manager1", Role: "manager", RoleID: "manager"}
	node := "/api/nodes/" + auditTestLocal
	with := func(at, action, id, result string) AuditEntry {
		e := auditPost("2026-12-22 08:0"+at, node+action)
		e.CommandID, e.Result = id, result
		return e
	}
	preflight, install, cancel, start := node+"/system-packages/preflight", node+"/system-packages/install", node+"/system-packages/cancel", node+"/terminal/start"
	f.record(with("0:00", "/system-packages/preflight", "batch1", "预检共 2 个包"), with("1:00", "/system-packages/install", "batch1", "新装 2 个、升级 0 个"),
		with("2:00", "/system-packages/cancel", "batch1", ""), with("3:00", "/terminal/start", "run1", ""))
	started, done := "q="+url.QueryEscape("已开始"), "q="+url.QueryEscape("HTTP 200")
	f.wantPaths(manager, started, start, install)
	f.wantPaths(manager, done, cancel, preflight)
	f.wantPaths(manager, started+"&from=2026-12-22T08:00&to=2026-12-22T08:00")
	f.wantPaths(auditAdmin, started, start)
	f.wantPaths(auditAdmin, done, cancel, install, preflight)

	for _, tc := range []struct {
		method, path, id string
		status           int
		want             string
	}{
		{http.MethodPost, start, "c1", 200, "已开始"},
		{http.MethodPost, node + "/terminal", "c1", 200, "已开始"},
		{http.MethodPost, install, "c1", 200, "已开始"},
		{http.MethodPost, "/api/nodes/" + auditTestChild + "/terminal/start", "c1", 200, "已开始"},
		{http.MethodPost, start, "c1", 502, "失败（HTTP 502）"},
		{http.MethodPost, start, "", 200, "完成（HTTP 200）"},
		{http.MethodGet, start, "c1", 200, "完成（HTTP 200）"},
		{http.MethodPost, preflight, "c1", 200, "完成（HTTP 200）"},
		{http.MethodPost, cancel, "c1", 200, "完成（HTTP 200）"},
		{http.MethodPost, node + "/terminal/stop/c1", "c1", 200, "完成（HTTP 200）"},
		{http.MethodPost, node + "/services/terminal/start", "c1", 200, "完成（HTTP 200）"},
	} {
		if got := auditOutcome(AuditEntry{Method: tc.method, Path: tc.path, CommandID: tc.id, Status: tc.status}); got != tc.want {
			t.Errorf("%s %s %q %d: %s, want %s", tc.method, tc.path, tc.id, tc.status, got, tc.want)
		}
	}
}

// Commands, bodies and results neither come back to nor can be found by an
// account other than the super administrator, and operations it may not see
// are not even counted.
func TestAuditSearchKeepsWhatAnAccountMayNotSee(t *testing.T) {
	f := newAuditSearchFixture(t)
	for name, nodes := range map[string][]string{"manager1": nil, "limited": {auditTestOther}} {
		if err := f.api.accounts.create(name, "manager", "test-password-123"); err != nil {
			t.Fatal(err)
		}
		if err := f.api.accounts.setNodeAccess(name, nodes == nil, nodes); err != nil {
			t.Fatal(err)
		}
	}
	manager, limited := principal{Username: "manager1", Role: "manager", RoleID: "manager"}, principal{Username: "limited", Role: "manager", RoleID: "manager"}
	node, other := "/api/nodes/"+auditTestLocal, "/api/nodes/"+auditTestOther
	secret := auditPost("2026-10-01 08:00:00", other+"/terminal/start")
	secret.CommandID, secret.Command, secret.Query, secret.Result, secret.Request = "id1", "mysql -pS3cret", "path=/hidden", "影响 77 行", json.RawMessage(`{"note":"机密备注"}`)
	ended := auditPost("2026-10-01 08:00:09", other+"/terminal/id1")
	ended.Method, ended.CommandID, ended.Command, ended.Result, ended.Exit = "END", "id1", "mysql -pS3cret", "结束摘要", &auditExit{Code: 3}
	f.record(secret, ended, auditPost("2026-12-22 08:00:00", node+"/services/app/restart"), auditPost("2026-12-22 08:01:00", other+"/services/db/restart"),
		auditPost("2026-12-22 08:02:00", other+"/resource-tune"), auditPost("2026-12-22 08:03:00", "/api/users"))

	for _, q := range []string{"S3cret", "mysql", "path=/hidden", "影响 77 行", "机密备注", "note", "结束摘要"} {
		query := "q=" + url.QueryEscape(q)
		if got := f.search(auditAdmin, query); got.Total != 1 {
			t.Errorf("the super administrator does not find %q: %+v", q, got)
		}
		for _, who := range []principal{manager, limited} {
			if got := f.search(who, query); got.Total != 0 || len(got.Entries) != 0 || got.Truncated {
				t.Errorf("%s finds %q: %+v", who.Username, q, got)
			}
		}
	}
	for _, who := range []principal{manager, limited} {
		raw := f.get(who, "q="+url.QueryEscape("退出码 3")).Body.String()
		if !strings.Contains(raw, `"total":1`) || !strings.Contains(raw, `"code":3`) || strings.Contains(raw, "S3cret") || strings.Contains(raw, "hidden") || strings.Contains(raw, "77") || strings.Contains(raw, "机密") || strings.Contains(raw, "结束摘要") {
			t.Errorf("%s reads details: %s", who.Username, raw)
		}
	}
	f.wantPaths(auditAdmin, "all=1", "/api/users", other+"/resource-tune", other+"/services/db/restart", node+"/services/app/restart", other+"/terminal/start")
	f.wantPaths(manager, "all=1", "/api/users", other+"/services/db/restart", node+"/services/app/restart", other+"/terminal/start")
	f.wantPaths(limited, "all=1", other+"/services/db/restart", other+"/terminal/start")
	for _, q := range []string{"调整资源占用", "resource-tune"} {
		f.wantPaths(manager, "q="+url.QueryEscape(q))
	}
	f.wantPaths(auditAdmin, "q="+url.QueryEscape("调整资源占用"), other+"/resource-tune")
	for _, q := range []string{"智能体-应用77", auditTestLocal, "创建账号"} {
		f.wantPaths(limited, "q="+url.QueryEscape(q))
	}
	if w := f.get(principal{Username: "v", Role: "viewer", RoleID: "viewer"}, "all=1"); w.Code != http.StatusForbidden {
		t.Errorf("a viewer searches: %d", w.Code)
	}
}

// Past the limit entries are counted, not returned.
func TestAuditSearchLimit(t *testing.T) {
	f := newAuditSearchFixture(t)
	for i := 0; i < 7; i++ {
		f.record(auditPost(fmt.Sprintf("2026-10-%02d 08:00:00", i+1), fmt.Sprintf("/api/a%d", i)), auditPost(fmt.Sprintf("2026-12-%02d 08:00:00", i+1), "/api/b"))
	}
	got := f.search(auditAdmin, "all=1&limit=9")
	if paths := strings.Join(auditPaths(got.Entries), " "); paths != "/api/b /api/b /api/b /api/b /api/b /api/b /api/b /api/a6 /api/a5" || got.Total != 14 || !got.Truncated || got.Limit != 9 || got.ScannedDays != 14 {
		t.Errorf("limited: %+v", got)
	}
	if got := f.search(auditAdmin, "q=/api/a&limit=7"); got.Total != 7 || got.Truncated || len(got.Entries) != 7 {
		t.Errorf("exactly the limit: %+v", got)
	}
	for value, want := range map[string]int{"0": 2000, "-3": 2000, "x": 2000, "": 2000, "5000": 5000, "9999": 5000} {
		if got := f.search(auditAdmin, "all=1&limit="+value); got.Limit != want || got.Total != 14 || got.Truncated {
			t.Errorf("limit %q: %d", value, got.Limit)
		}
	}
	// Long SQL is cut off by its size, and no older entry follows.
	long := auditPost("2026-12-22 08:00:00", "/api/long")
	long.Command = strings.Repeat("x", auditSearchMaxBytes/2)
	f.record(long, long, long)
	if got := f.search(auditAdmin, "all=1"); len(got.Entries) != 2 || got.Total != 17 || !got.Truncated {
		t.Errorf("by size: %d of %d", len(got.Entries), got.Total)
	}
}

// Operations are recorded while a search runs, a day archived meanwhile is
// read from its zip, and the search ends when nobody waits for it.
func TestAuditSearchDoesNotHoldUpTheRecord(t *testing.T) {
	a, clock, _ := auditAt(t, "2026-12-23 10:00:00")
	all := auditSearch{limit: 10, detail: true, visible: func(string) bool { return true }}
	a.write(AuditEntry{Time: "2026-12-23 10:00:00", Path: "/new"})
	a.write(AuditEntry{Time: "2026-11-24 10:00:00", Path: "/archived-meanwhile"})
	s := all
	s.match = func(e AuditEntry) bool {
		if e.Path == "/new" {
			*clock = clock.AddDate(0, 0, 1)
			a.write(AuditEntry{Time: "2026-12-24 00:00:00", Path: "/meanwhile"})
			if _, err := os.Stat(filepath.Join(a.dir, "audit-2026-11-24.log")); !os.IsNotExist(err) {
				t.Errorf("not archived: %v", err)
			}
		}
		return true
	}
	got, err := a.Search(context.Background(), s)
	if err != nil || strings.Join(auditPaths(got.Entries), " ") != "/new /archived-meanwhile" || got.ScannedDays != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if err := a.Clear(); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Search(context.Background(), all); err != nil || got.Total != 0 || got.ScannedDays != 0 || got.Entries == nil {
		t.Fatalf("after clearing: %+v %v", got, err)
	}
	for i := 0; i < 3; i++ {
		a.write(AuditEntry{Time: fmt.Sprintf("2026-12-2%d 10:00:00", i), Path: "/x"})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := 0
	s.match = func(AuditEntry) bool { seen++; cancel(); return true }
	if _, err := a.Search(ctx, s); err != context.Canceled || seen != 1 {
		t.Fatalf("not given up: %v after %d", err, seen)
	}
}

// auditWithin fails the test when f takes so long that it must be stuck.
func auditWithin(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("%s is stuck", what)
	}
}

// Windows neither removes nor replaces a file that is open: clearing and
// archiving wait for the day being read, and for no more than that. Recording
// and other searches do not wait for it.
func TestAuditFilesStayWhileTheyAreRead(t *testing.T) {
	everything := auditSearch{limit: 100, detail: true, visible: func(string) bool { return true }}
	for _, held := range []string{"/daily", "/zip"} {
		for _, change := range []string{"clear", "archive"} {
			t.Run(change+held, func(t *testing.T) {
				a, clock, _ := auditAt(t, "2026-12-23 10:00:00")
				a.write(AuditEntry{Time: "2026-10-05 08:00:00", Path: "/zip"})
				*clock = clock.AddDate(0, 0, 1)
				a.write(AuditEntry{Time: "2026-12-24 08:00:00", Path: "/daily"})
				a.write(AuditEntry{Time: "2026-11-25 08:00:00", Path: "/oldest"}) // archived the next day
				files := []string{"audit-2026-10.zip", "audit-2026-11-25.log", "audit-2026-12-24.log"}
				left := func() (names []string) {
					entries, err := os.ReadDir(a.dir)
					if err != nil {
						t.Fatal(err)
					}
					for _, entry := range entries {
						if !strings.HasPrefix(entry.Name(), ".") { // a zip being written
							names = append(names, entry.Name())
						}
					}
					return names
				}
				if got := left(); !reflect.DeepEqual(got, files) {
					t.Fatalf("files: %v", got)
				}

				reading, release, searched := make(chan struct{}), make(chan struct{}), make(chan error, 1)
				var once sync.Once
				letGo := func() { once.Do(func() { close(release) }) }
				defer letGo()
				s := everything
				s.visible = func(path string) bool {
					if path == held {
						close(reading)
						<-release
					}
					return true
				}
				go func() { _, err := a.Search(context.Background(), s); searched <- err }()
				auditWithin(t, "the search", func() { <-reading })
				auditWithin(t, "recording during a search", func() { a.write(AuditEntry{Time: "2026-12-24 09:00:00", Path: "/meanwhile"}) })
				auditWithin(t, "a second search", func() {
					if got, err := a.Search(context.Background(), everything); err != nil || got.Total != 4 {
						t.Errorf("a second search: %+v %v", got, err)
					}
				})

				changed := make(chan error, 1)
				if change == "archive" {
					*clock = clock.AddDate(0, 0, 1)
				}
				go func() {
					if change == "clear" {
						changed <- a.Clear()
						return
					}
					a.write(AuditEntry{Time: "2026-12-25 00:00:00", Path: "/next-day"})
					changed <- nil
				}()
				select {
				case err := <-changed:
					t.Fatalf("did not wait for the file being read: %v", err)
				case <-time.After(200 * time.Millisecond):
				}
				if got := left(); !reflect.DeepEqual(got, files) {
					t.Fatalf("files removed or replaced while one is read: %v", got)
				}
				letGo()
				auditWithin(t, change, func() {
					if err := <-changed; err != nil {
						t.Error(err)
					}
					if err := <-searched; err != nil {
						t.Error(err)
					}
				})
				want := []string(nil)
				if change == "archive" {
					want = []string{"audit-2026-10.zip", "audit-2026-11.zip", "audit-2026-12-24.log", "audit-2026-12-25.log"}
				}
				if got := left(); !reflect.DeepEqual(got, want) {
					t.Fatalf("files after: %v, want %v", got, want)
				}
			})
		}
	}
}

// auditTestLog collects what is logged.
type auditTestLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *auditTestLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *auditTestLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// Searches of daily files and zips, recording, archiving and clearing all at
// once: nothing gets stuck or fails, nor does a search come upon a file that
// goes away under it.
func TestAuditSearchWhileRecordingAndClearing(t *testing.T) {
	a, _, _ := auditAt(t, "2026-12-23 10:00:00")
	first := time.Date(2026, 12, 23, 10, 0, 0, 0, time.Local)
	var days int32
	a.now = func() time.Time { return first.AddDate(0, 0, int(atomic.LoadInt32(&days))) }
	// fill leaves an entry in the zip of October and one in a daily file.
	fill := func() {
		a.write(AuditEntry{Time: "2026-10-05 08:00:00", Path: "/zip"})
		atomic.AddInt32(&days, 1)
		a.write(AuditEntry{Time: a.now().Format(auditTimeLayout), Path: "/daily"})
	}
	var logged auditTestLog
	before := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(before)

	fill()
	s := auditSearch{limit: 5000, detail: true, visible: func(string) bool { return true }}
	stop := make(chan struct{})
	var running, ready sync.WaitGroup
	loop := func(once func()) {
		running.Add(1)
		ready.Add(1)
		go func() {
			defer running.Done()
			once()
			ready.Done()
			for {
				select {
				case <-stop:
					return
				default:
					once()
				}
			}
		}()
	}
	for i := 0; i < 4; i++ {
		seenFirst := false
		loop(func() {
			got, err := a.Search(context.Background(), s)
			if err != nil {
				t.Errorf("search: %v", err)
			}
			if !seenFirst { // nothing has been cleared yet
				seenFirst = true
				if paths := strings.Join(auditPaths(got.Entries), " "); !strings.Contains(paths, "/daily") || !strings.Contains(paths, "/zip") {
					t.Errorf("the first search did not read both kinds of file: %s", paths)
				}
			}
		})
	}
	loop(func() { a.ReadLast(100) })
	loop(func() {
		a.write(AuditEntry{Time: "2026-12-23 10:00:01", Path: "/recorded"})
		time.Sleep(time.Millisecond)
	})
	auditWithin(t, "searching, recording and clearing at once", func() {
		ready.Wait()
		for i := 0; i < 25; i++ {
			fill()
			if err := a.Clear(); err != nil {
				t.Errorf("clear: %v", err)
			}
		}
		close(stop)
		running.Wait()
	})
	for _, line := range strings.Split(strings.TrimSpace(logged.String()), "\n") {
		if !strings.Contains(line, "已归档") {
			t.Errorf("logged: %s", line)
		}
	}
	if err := a.Clear(); err != nil {
		t.Fatal(err)
	}
	a.write(AuditEntry{Time: "2026-12-23 11:00:00", Path: "/after"})
	if got, err := a.Search(context.Background(), s); err != nil || strings.Join(auditPaths(got.Entries), " ") != "/after" {
		t.Fatalf("after clearing: %+v %v", got, err)
	}
}

// The Server names operations as the page does.
func TestAuditLabelsFollowThePage(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("web", "app", "operations.js"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(source)
	page = page[strings.Index(page, "function auditLabel(e)"):strings.Index(page, "function auditMerge(")]
	name := func(id string) string { return "<" + id + ">" }
	is := func(method, path, want string) {
		t.Helper()
		if got := auditLabel(AuditEntry{Method: method, Path: path}, name); got != want {
			t.Errorf("%s %s: %q, the page shows %q", method, path, got, want)
		}
	}
	// Rows such as [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/start$/, x => `启动服务 ${x[2]}`],
	rows := regexp.MustCompile(`(?m)^\s*\[/\^(.+)\$/, (?:x|\(\)) => (?:m === 'DELETE' \? ([\x60'].*?[\x60']) : )?([\x60'].*?[\x60'])\],$`).FindAllStringSubmatch(page, -1)
	if len(rows) != len(auditNodeLabels) || strings.Count(page, "[/^") != len(rows) {
		t.Fatalf("the page names %d operations on machines (%d read), the Server %d", strings.Count(page, "[/^"), len(rows), len(auditNodeLabels))
	}
	text := func(literal string) string {
		return strings.ReplaceAll(strings.Trim(literal, "`'"), "${x[2]}", "名 称")
	}
	optional := regexp.MustCompile(`\(([^()]*)\)\?`)
	for _, row := range rows {
		pattern := strings.ReplaceAll(row[1], `\/`, "/")
		pattern = strings.Replace(pattern, "([^/]+)", "n1", 1)
		pattern = strings.ReplaceAll(pattern, "([^/]+)", "名 称")
		pattern = strings.ReplaceAll(pattern, "[^/]+", "id")
		// Without what is optional, and with it.
		for _, path := range []string{optional.ReplaceAllString(pattern, ""), optional.ReplaceAllString(pattern, "$1")} {
			path = strings.NewReplacer("(query|batch)", "query", "cert[a-z]*", "certs", "(.*)", "other", "/.*", "/part").Replace(path)
			is(http.MethodPost, path, "[<n1>] "+text(row[3]))
			if row[2] != "" {
				is(http.MethodDelete, path, "[<n1>] "+text(row[2]))
			}
		}
	}
	for request, want := range map[string]string{
		"PUT /api/mcp": "修改 MCP 接入设置", "PUT /api/server/transfer-limit": "修改传输限速", "POST /api/mcp/tokens": "生成 MCP 令牌",
		"PUT /api/mcp/tokens/t1": "修改 MCP 令牌名称", "POST /api/mcp/tokens/t1/reset": "重置 MCP 令牌密钥", "DELETE /api/mcp/tokens/t1": "撤销 MCP 令牌",
		"POST /api/users": "创建账号", "POST /api/users/password": "修改本人密码", "PUT /api/users/li%20si/nodes": "修改账号机器权限 li si", "POST /api/users/a%zz/role": "修改账号角色 a%zz",
		"POST /api/users/li/reset": "重置账号密码 li", "DELETE /api/users/li": "删除账号 li", "DELETE /api/users/password": "DELETE /api/users/password",
		"POST /api/roles": "创建角色", "PUT /api/roles/r1": "修改角色权限 r1", "DELETE /api/roles/r1": "删除角色 r1",
		"POST /api/children": "添加或修改下级控制端", "POST /api/children/remove": "移除下级控制端", "POST /api/children/reconnect": "重新连接下级控制端",
		"POST /api/children/retrust": "重新信任下级控制端", "POST /api/children/upgrade": "升级下级控制端", "POST /api/dial/edit": "修改拨号地址",
		"POST /api/audit/clear": "POST /api/audit/clear", "GET /api/users/li": "GET /api/users/li", "POST /api/users/a/b/role": "POST /api/users/a/b/role",
	} {
		method, path, _ := strings.Cut(request, " ")
		is(method, path, want)
		if words := strings.Fields(want)[0]; !strings.Contains(want, "/api/") && !strings.Contains(page, words) {
			t.Errorf("the page has no %q", want)
		}
	}
	for _, tc := range []struct{ path, tool, want string }{
		{"/api/nodes/n1/services", "列出机器上的服务", "[<n1>] 列出机器上的服务（services）"}, {"/api/nodes/n1", "查看", "[<n1>] 查看"}, {"/api/nodes/n1/", "", "[<n1>] MCP 调用"},
		{"/api/nodes", "列出机器", "列出机器（/api/nodes）"}, {"/api/nodes/", "", "MCP 调用（/api/nodes/）"},
	} {
		if got := auditLabel(AuditEntry{Method: "MCP", Path: tc.path, Tool: tc.tool}, name); got != tc.want {
			t.Errorf("MCP %s: %q, want %q", tc.path, got, tc.want)
		}
	}
}
