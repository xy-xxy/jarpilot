package agent

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestRedisRESPBoundariesAndNil(t *testing.T) {
	for _, body := range []string{
		"+OK\n", "$oops\r\n", "$-2\r\n", "*-2\r\n", ":NaN\r\n", "$999999999999999999\r\n", "*999999999\r\n",
		"$1\r\nx!!", strings.Repeat("*1\r\n", redisReplyMaxDepth+2) + "+OK\r\n", "+" + strings.Repeat("x", redisReplyMaxLine) + "\r\n",
	} {
		rc := &redisClient{r: bufio.NewReader(strings.NewReader(body))}
		if _, err := rc.readReply(0); err == nil {
			t.Errorf("unsafe/malformed RESP was accepted: %.30q", body)
		}
	}
	for _, test := range []struct{ input, want string }{{"$0\r\n\r\n", ""}, {"$-1\r\n", "(nil)"}, {"*0\r\n", "(empty)"}, {"*2\r\n$0\r\n\r\n$-1\r\n", "1) \n2) (nil)"}} {
		rc := &redisClient{r: bufio.NewReader(strings.NewReader(test.input))}
		got, err := rc.readReply(0)
		if err != nil || got != test.want {
			t.Errorf("RESP empty/nil formatting: got %q %v, want %q", got, err, test.want)
		}
	}
}

func readRedisTestCommand(reader *bufio.Reader) ([]string, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if len(line) < 4 || line[0] != '*' {
		return nil, fmt.Errorf("invalid array header")
	}
	count, err := strconv.Atoi(strings.TrimSuffix(line[1:], "\r\n"))
	if err != nil || count < 1 || count > 100 {
		return nil, fmt.Errorf("invalid command count")
	}
	args := make([]string, count)
	for i := range args {
		line, err = reader.ReadString('\n')
		if err != nil || len(line) < 4 || line[0] != '$' {
			return nil, fmt.Errorf("invalid bulk header")
		}
		length, err := strconv.Atoi(strings.TrimSuffix(line[1:], "\r\n"))
		if err != nil || length < 0 || length > 4<<20 {
			return nil, fmt.Errorf("invalid bulk length")
		}
		buf := make([]byte, length+2)
		if _, err := io.ReadFull(reader, buf); err != nil {
			return nil, err
		}
		if string(buf[length:]) != "\r\n" {
			return nil, fmt.Errorf("invalid bulk terminator")
		}
		args[i] = string(buf[:length])
	}
	return args, nil
}

func fakeRedisData(t *testing.T, reply func([]string) string) (proto.DBConn, func() [][]string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mutex sync.Mutex
	var commands [][]string
	var connections []net.Conn
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mutex.Lock()
			connections = append(connections, conn)
			mutex.Unlock()
			go func() {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				for {
					args, err := readRedisTestCommand(reader)
					if err != nil {
						return
					}
					mutex.Lock()
					commands = append(commands, args)
					mutex.Unlock()
					if _, err := io.WriteString(conn, reply(args)); err != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		mutex.Lock()
		defer mutex.Unlock()
		for _, conn := range connections {
			conn.Close()
		}
	})
	return proto.DBConn{Name: "redis-test", Type: "redis", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}, func() [][]string {
		mutex.Lock()
		defer mutex.Unlock()
		return append([][]string{}, commands...)
	}
}

func redisTestManager(t *testing.T, cfg proto.DBConn) *DBManager {
	t.Helper()
	manager := NewDBManager(t.TempDir())
	if err := manager.Set(cfg); err != nil {
		t.Fatal(err)
	}
	return manager
}

func redisTestPayload(manager *DBManager, operation, key string) proto.DBDataPayload {
	return proto.DBDataPayload{Name: "redis-test", Op: operation, Key: key, Expected: manager.List()[0].Revision}
}

func TestRedisDataStructuredScanAndACL(t *testing.T) {
	cfg, commands := fakeRedisData(t, func(args []string) string {
		if args[0] == "SCAN" {
			return "*2\r\n$1\r\n9\r\n*3\r\n$0\r\n\r\n$3\r\n a \r\n$0\r\n\r\n"
		}
		return "+OK\r\n"
	})
	cfg.User, cfg.Password, cfg.DBName = "named-user", "a password\r\n", "1"
	manager := redisTestManager(t, cfg)
	p := redisTestPayload(manager, "scan", "")
	p.Pattern, p.Limit = "a b*\r\n", 50
	out, err := manager.RedisData(p)
	if err != nil {
		t.Fatal(err)
	}
	keys := out["keys"].([]map[string]any)
	if len(keys) != 2 || keys[0]["key"] != "" || keys[1]["key"] != " a " || out["cursor"] != "9" || out["expected"] != p.Expected {
		t.Fatalf("SCAN lost empty/whitespace keys, deduplication, or cursor: %#v", out)
	}
	got := commands()
	if len(got) != 3 || len(got[0]) != 3 || got[0][1] != cfg.User || got[0][2] != cfg.Password || got[1][0] != "SELECT" || got[2][0] != "SCAN" || got[2][3] != p.Pattern {
		t.Fatalf("structured Redis AUTH/SCAN arguments were split or changed: command count=%d", len(got))
	}
	p.Cursor = "0 MATCH *"
	if _, err := manager.RedisData(p); err == nil || len(commands()) != len(got) {
		t.Fatal("invalid cursor was sent to Redis")
	}
}

func TestRedisDataScanDoesNotReturnOversizedJSONOrLoseKeys(t *testing.T) {
	var response strings.Builder
	response.WriteString("*2\r\n$1\r\n0\r\n*258\r\n")
	for i := 0; i < 258; i++ {
		key := fmt.Sprintf("%04d", i) + strings.Repeat("<", redisDataMaxKey-4)
		fmt.Fprintf(&response, "$%d\r\n%s\r\n", len(key), key)
	}
	cfg, _ := fakeRedisData(t, func([]string) string { return response.String() })
	manager := redisTestManager(t, cfg)
	if out, err := manager.RedisData(redisTestPayload(manager, "scan", "")); err == nil || out != nil {
		t.Fatal("oversized SCAN should fail explicitly, not exceed JSON frame limits or silently discard keys")
	}
}

func isolatedRedis(t *testing.T) proto.DBConn {
	t.Helper()
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server unavailable; fake RESP coverage still runs")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	dir := t.TempDir()
	command := exec.Command(binary, "--bind", "127.0.0.1", "--port", strconv.Itoa(port), "--save", "", "--appendonly", "no", "--dir", dir, "--logfile", filepath.Join(dir, "redis.log"))
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	cfg := proto.DBConn{Name: "redis-test", Type: "redis", Host: "127.0.0.1", Port: port}
	for i := 0; i < 100; i++ {
		conn, err := redisConnect(cfg)
		if err == nil {
			conn.close()
			return cfg
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("isolated Redis did not start")
	return cfg
}

func redisReadForTest(t *testing.T, manager *DBManager, key string) map[string]any {
	t.Helper()
	out, err := manager.RedisData(redisTestPayload(manager, "get", key))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func redisWriteForTest(t *testing.T, manager *DBManager, p proto.DBDataPayload) {
	t.Helper()
	if _, err := manager.RedisData(p); err != nil {
		t.Fatal(err)
	}
}

func TestRedisDataRealTypesAndAtomicConflicts(t *testing.T) {
	cfg := isolatedRedis(t)
	manager := redisTestManager(t, cfg)
	client, err := redisConnect(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	for _, test := range []struct {
		key, typ, value string
		entries         []proto.DBRedisEntry
	}{
		{"", "string", "", nil},
		{" whitespace key ", "string", "a\r\nquoted'\"value\x00", nil},
		{"hash", "hash", "", []proto.DBRedisEntry{{Field: "", Value: ""}, {Field: " field ", Value: "value"}}},
		{"list", "list", "", []proto.DBRedisEntry{{Value: ""}, {Value: "same"}, {Value: "same"}}},
		{"set", "set", "", []proto.DBRedisEntry{{Value: ""}, {Value: "entry"}}},
		{"zset", "zset", "", []proto.DBRedisEntry{{Value: "", Score: "-inf"}, {Value: "member", Score: "1.25"}, {Value: "high", Score: "+inf"}}},
	} {
		t.Run(test.typ+test.key, func(t *testing.T) {
			p := redisTestPayload(manager, "set", test.key)
			p.KeyType, p.Value, p.Entries = test.typ, test.value, test.entries
			redisWriteForTest(t, manager, p)
			out := redisReadForTest(t, manager, test.key)
			if out["key_type"] != test.typ || out["exists"] != true || out["row_token"] == "" || out["truncated"] != false || out["ttl"] != int64(-1) {
				t.Fatalf("new key was not correctly readable: %#v", out)
			}
			if test.typ == "string" && out["value"] != test.value {
				t.Fatalf("binary-safe string arguments changed: %#v", out)
			}
			if test.typ != "string" && len(out["entries"].([]proto.DBRedisEntry)) != len(test.entries) {
				t.Fatalf("collection members were lost: %#v", out)
			}
			if _, err := manager.RedisData(p); err == nil {
				t.Fatal("tokenless creation overwrote an existing key")
			}
			p.RowToken = out["row_token"].(string)
			p.KeyType, p.Value, p.Entries = "string", "replacement", nil
			redisWriteForTest(t, manager, p)
			if redisReadForTest(t, manager, test.key)["value"] != "replacement" {
				t.Fatal("whole-value replacement did not apply")
			}
			if _, err := manager.RedisData(p); err == nil {
				t.Fatal("consumed token was reused")
			}
			out = redisReadForTest(t, manager, test.key)
			if _, err := client.do("SET", test.key, "external write"); err != nil {
				t.Fatal(err)
			}
			p.RowToken = out["row_token"].(string)
			if _, err := manager.RedisData(p); err == nil {
				t.Fatal("concurrent external write was overwritten")
			}
			if got, _ := client.do("GET", test.key); got != "external write" {
				t.Fatal("conflicting write changed original data")
			}
			out = redisReadForTest(t, manager, test.key)
			p = redisTestPayload(manager, "delete", test.key)
			p.RowToken = out["row_token"].(string)
			redisWriteForTest(t, manager, p)
			if redisReadForTest(t, manager, test.key)["exists"] != false {
				t.Fatal("selected key was not deleted")
			}
		})
	}
}

func TestRedisDataRealTTLTruncationAndConnectionRevision(t *testing.T) {
	cfg := isolatedRedis(t)
	manager := redisTestManager(t, cfg)
	client, err := redisConnect(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	seconds := int64(60)
	p := redisTestPayload(manager, "set", "ttl")
	p.KeyType, p.Value, p.TTL = "string", "original", &seconds
	redisWriteForTest(t, manager, p)
	out := redisReadForTest(t, manager, "ttl")
	time.Sleep(30 * time.Millisecond)
	p.RowToken, p.TTL, p.Value = out["row_token"].(string), nil, "updated"
	redisWriteForTest(t, manager, p)
	remaining, _ := client.do("PTTL", "ttl")
	millis, _ := strconv.Atoi(remaining)
	if millis <= 0 || millis > 60000 {
		t.Fatalf("nil TTL did not preserve expiry: %s", remaining)
	}
	out = redisReadForTest(t, manager, "ttl")
	_, _ = client.do("EXPIRE", "ttl", "90")
	p = redisTestPayload(manager, "expire", "ttl")
	p.RowToken, p.TTL = out["row_token"].(string), &seconds
	if _, err := manager.RedisData(p); err == nil {
		t.Fatal("concurrently changed TTL was overwritten")
	}
	out = redisReadForTest(t, manager, "ttl")
	permanent := int64(-1)
	p.RowToken, p.TTL = out["row_token"].(string), &permanent
	redisWriteForTest(t, manager, p)
	if got, _ := client.do("TTL", "ttl"); got != "-1" {
		t.Fatal("-1 TTL did not persist the key")
	}
	zero := int64(0)
	p.TTL = &zero
	if _, err := manager.RedisData(p); err == nil {
		t.Fatal("TTL=0 was accepted as an accidental delete")
	}
	if _, err := client.do("SET", "large", strings.Repeat("x", redisDataMaxBytes+1)); err != nil {
		t.Fatal(err)
	}
	out = redisReadForTest(t, manager, "large")
	if out["truncated"] != true || out["row_token"] != "" || len(out["value"].(string)) != redisDataMaxBytes {
		t.Fatal("large string did not become a bounded read-only preview")
	}
	args := []string{"RPUSH", "large-list"}
	for i := 0; i < redisDataMaxEntries+1; i++ {
		args = append(args, strconv.Itoa(i))
	}
	if _, err := client.do(args...); err != nil {
		t.Fatal(err)
	}
	out = redisReadForTest(t, manager, "large-list")
	if out["truncated"] != true || out["row_token"] != "" || len(out["entries"].([]proto.DBRedisEntry)) != redisDataMaxEntries {
		t.Fatal("large collection did not become a bounded read-only preview")
	}
	for i := 0; i < redisDataMaxEntries; i++ {
		if _, err := client.do("HSET", "full-hash", strconv.Itoa(i), strings.Repeat("h", 65)); err != nil {
			t.Fatal(err)
		}
	}
	out = redisReadForTest(t, manager, "full-hash")
	if out["truncated"] != false || out["row_token"] == "" || len(out["entries"].([]proto.DBRedisEntry)) != redisDataMaxEntries {
		t.Fatal("a complete 200-member hash became unnecessarily read-only")
	}
	if _, err := client.do("XADD", "stream", "*", "field", "value"); err != nil {
		t.Fatal(err)
	}
	out = redisReadForTest(t, manager, "stream")
	if out["key_type"] != "stream" || out["read_only"] != true || out["row_token"] != "" {
		t.Fatal("unsupported type was made writable")
	}
	_, _ = client.do("SET", "binary", string([]byte{0xff, 0xfe}))
	out = redisReadForTest(t, manager, "binary")
	if out["binary"] != true || out["row_token"] != "" {
		t.Fatal("invalid UTF-8 was made editable through lossy JSON")
	}
	_, _ = client.do("SET", "encoded-snapshot", strings.Repeat("<", redisDataMaxBytes))
	out = redisReadForTest(t, manager, "encoded-snapshot")
	if out["read_only"] != true || out["row_token"] != "" || len(out["value"].(string)) != redisDataMaxBytes || out["warning"] == nil {
		t.Fatal("snapshot-cache size limit should retain readable data with an explicit read-only warning")
	}
	out = redisReadForTest(t, manager, "ttl")
	p = redisTestPayload(manager, "delete", "ttl")
	p.RowToken = out["row_token"].(string)
	if err := manager.Set(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.RedisData(p); err == nil {
		t.Fatal("old connection revision was accepted")
	}
	if got, _ := client.do("GET", "ttl"); got != "updated" {
		t.Fatal("revision conflict removed the key")
	}
}

func TestRedisDataRealACLReplacementFailureKeepsOriginal(t *testing.T) {
	cfg := isolatedRedis(t)
	client, err := redisConnect(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	if _, err := client.do("ACL", "SETUSER", "gui", "on", ">test-password", "~*", "+@all", "-rename"); err != nil {
		t.Skipf("isolated Redis lacks ACL support: %v", err)
	}
	_, _ = client.do("HSET", "protected", "field", "original")
	cfg.User, cfg.Password = "gui", "test-password"
	manager := redisTestManager(t, cfg)
	out := redisReadForTest(t, manager, "protected")
	p := redisTestPayload(manager, "set", "protected")
	p.RowToken, p.KeyType, p.Entries = out["row_token"].(string), "list", []proto.DBRedisEntry{{Value: "first"}, {Value: "second"}}
	if _, err := manager.RedisData(p); err == nil {
		t.Fatal("RENAME-denied replacement claimed success")
	}
	if got, _ := client.do("HGET", "protected", "field"); got != "original" {
		t.Fatal("failed replacement destroyed original key")
	}
	reply, err := client.doValue("SCAN", "0", "MATCH", "protected\x00jarpilot-*", "COUNT", "100")
	if err != nil || len(reply.array) != 2 || len(reply.array[1].array) != 0 {
		t.Fatalf("failed replacement leaked its temporary key: %v", err)
	}
}
