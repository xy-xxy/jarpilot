package agent

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"jarpilot/internal/proto"
)

func TestCacheConnectionPingRelayAndConsoleRestriction(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	dir := t.TempDir()
	m := NewDBManager(dir)
	conn := proto.DBConn{
		Name:     "cache-his",
		Type:     "cache",
		Host:     "127.0.0.1",
		Port:     port,
		User:     "_SYSTEM",
		Password: "CacheSecretPassword!23",
		DBName:   "USER",
	}
	if err := m.Set(conn); err != nil {
		t.Fatalf("Set cache connection failed: %v", err)
	}
	// Empty DBName (Namespace) is also valid for cache.
	if err := m.Set(proto.DBConn{Name: "cache-empty-ns", Type: "cache", Host: "127.0.0.1", Port: port}); err != nil {
		t.Fatalf("Set cache with empty Namespace failed: %v", err)
	}

	var rev string
	for _, item := range m.List() {
		if item.Name == "cache-his" {
			rev = item.Revision
			if item.Password != "" {
				t.Fatal("List leaked cache password")
			}
		}
	}
	pingOK, err := m.PingExpected("cache-his", rev)
	if err != nil || pingOK["ok"] != true || pingOK["version"] != "TCP 连通" {
		t.Fatalf("cachePing active listener failed: %#v %v", pingOK, err)
	}

	// Relay open on @db:cache-his must succeed while listener is up.
	connector := &Connector{cfg: &AgentConfig{}, dbmgr: m}
	raw, _ := json.Marshal(proto.RelayPayload{ID: "r-cache", Service: "@db:cache-his"})
	if _, err := connector.handleRelay(proto.ActionRelayOpen, raw); err != nil {
		t.Fatalf("cache @db relay open failed: %v", err)
	}
	if c := connector.takeRelay("r-cache"); c != nil {
		_ = c.Close()
	}

	// Query, QueryBatch, and Data must all return the explicit Chinese message.
	if _, err := m.QueryExpected("cache-his", "SELECT 1", rev); err == nil || err.Error() != errCacheConsoleUnsupported {
		t.Fatalf("cache Query error = %v", err)
	}
	if _, err := m.QueryBatchExpected("cache-his", "SELECT 1; SELECT 2", rev); err == nil || err.Error() != errCacheConsoleUnsupported {
		t.Fatalf("cache QueryBatch error = %v", err)
	}
	if _, err := m.Data(proto.DBDataPayload{Name: "cache-his", Op: "tables", Expected: rev}); err == nil || err.Error() != errCacheConsoleUnsupported {
		t.Fatalf("cache Data error = %v", err)
	}

	// Close listener -> cachePing must return ok:false and redact secrets.
	_ = ln.Close()
	pingFail, err := m.PingExpected("cache-his", rev)
	if err != nil || pingFail["ok"] != false {
		t.Fatalf("cachePing closed listener should fail: %#v %v", pingFail, err)
	}
	if redacted := redactSQLDataError(conn, fmt.Errorf("failed auth with %s", conn.Password)); strings.Contains(redacted.Error(), conn.Password) {
		t.Fatalf("password leaked in error: %v", redacted)
	}
}

func TestMongoQueryParserAndDocumentFormatting(t *testing.T) {
	// 1. JSON / Extended JSON runCommand preserves key order in bson.D.
	parsed, err := parseMongoQuery(`{"find": "users", "filter": {"status": 1}, "limit": 50};`)
	if err != nil || parsed.kind != mongoCmdRunCommand || len(parsed.command) != 3 || parsed.command[0].Key != "find" || parsed.command[0].Value != "users" {
		t.Fatalf("parse JSON runCommand failed: %+v %v", parsed, err)
	}

	// 2. Shell list helpers.
	for _, q := range []string{"show dbs", "SHOW DATABASES;"} {
		if p, err := parseMongoQuery(q); err != nil || p.kind != mongoCmdListDatabases {
			t.Fatalf("parse %q = %+v, %v", q, p, err)
		}
	}
	for _, q := range []string{"show collections", "show tables", "db.getCollectionNames()", "db.getCollectionNames( )"} {
		if p, err := parseMongoQuery(q); err != nil || p.kind != mongoCmdListCollections {
			t.Fatalf("parse %q = %+v, %v", q, p, err)
		}
	}

	// 3. db.<coll>.find / findOne / countDocuments / count + getCollection.
	findCmd, err := parseMongoQuery(`db.users.find({"age": {"$gte": 18}, "note": "a,b)c"}, {"name": 1, "_id": 0}).sort({"age": -1}).skip(10).limit(25)`)
	if err != nil || findCmd.kind != mongoCmdFind || findCmd.collection != "users" || !findCmd.hasLimit || findCmd.limit != 25 || findCmd.skip != 10 || len(findCmd.sort) != 1 || len(findCmd.projection) != 2 {
		t.Fatalf("parse db.users.find chain failed: %+v %v", findCmd, err)
	}
	dottedCmd, err := parseMongoQuery(`db.fs.files.findOne({"filename": "report(1).pdf"})`)
	if err != nil || dottedCmd.kind != mongoCmdFind || dottedCmd.collection != "fs.files" || !dottedCmd.hasLimit || dottedCmd.limit != 1 {
		t.Fatalf("parse db.fs.files.findOne failed: %+v %v", dottedCmd, err)
	}
	getCollCmd, err := parseMongoQuery(`db.getCollection("user-events").countDocuments({"ok": true})`)
	if err != nil || getCollCmd.kind != mongoCmdCount || getCollCmd.collection != "user-events" || len(getCollCmd.filter) != 1 {
		t.Fatalf("parse db.getCollection countDocuments failed: %+v %v", getCollCmd, err)
	}
	countEmpty, err := parseMongoQuery(`db.orders.count()`)
	if err != nil || countEmpty.kind != mongoCmdCount || countEmpty.collection != "orders" || len(countEmpty.filter) != 0 {
		t.Fatalf("parse db.orders.count() failed: %+v %v", countEmpty, err)
	}

	// 4. Reject invalid or unsafe syntax with clear Chinese messages.
	for _, bad := range []string{
		"",
		"   ",
		"SELECT * FROM users",
		"{}",
		`{"ping": 1} {"dropDatabase": 1}`,
		`db.users.drop()`,
		`db.$cmd.find()`,
		`db.users.find({unquoted: 1})`,
		`db.users.find().limit(0)`,
		`db.users.find().skip(-1)`,
		`db.users.findOne().limit(5)`,
		`db.users.find({"a": 1}`,
		`db.users.count({}, {})`,
	} {
		if _, err := parseMongoQuery(bad); err == nil {
			t.Errorf("parseMongoQuery accepted invalid query %q", bad)
		}
	}

	// 5. Document formatting: empty result, _id first + alphabetical columns, 64-col cap, 500-doc cap.
	emptyOut := formatMongoDocuments(nil, false)
	if !reflect.DeepEqual(emptyOut["columns"], []string{"结果"}) || len(emptyOut["rows"].([][]string)) != 0 || emptyOut["text"] != "0 条文档" {
		t.Fatalf("empty docs formatting = %#v", emptyOut)
	}

	oid, _ := primitive.ObjectIDFromHex("65f1a2b3c4d5e6f7a8b9c0d1")
	ts := primitive.NewDateTimeFromTime(time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC))
	docs := []bson.D{
		{
			{Key: "zeta", Value: "last"},
			{Key: "_id", Value: oid},
			{Key: "alpha", Value: int64(42)},
			{Key: "nested", Value: bson.D{{Key: "k", Value: "v"}}},
			{Key: "tags", Value: bson.A{"x", "y"}},
			{Key: "at", Value: ts},
			{Key: "empty", Value: nil},
		},
	}
	formatted := formatMongoDocuments(docs, false)
	wantCols := []string{"_id", "alpha", "at", "empty", "nested", "tags", "zeta"}
	if !reflect.DeepEqual(formatted["columns"], wantCols) {
		t.Fatalf("columns = %v, want %v", formatted["columns"], wantCols)
	}
	row := formatted["rows"].([][]string)[0]
	if row[0] != "65f1a2b3c4d5e6f7a8b9c0d1" || row[1] != "42" || row[2] != "2026-05-01T12:30:00.000Z" || row[3] != "(null)" || row[4] != `{"k":"v"}` || row[5] != `["x","y"]` || row[6] != "last" {
		t.Fatalf("formatted row = %#v", row)
	}

	// 64-column cap and 500-doc truncation.
	var wideDoc bson.D
	for i := 0; i < 80; i++ {
		wideDoc = append(wideDoc, bson.E{Key: fmt.Sprintf("c%02d", i), Value: i})
	}
	var manyDocs []bson.D
	for i := 0; i < 505; i++ {
		if i == 0 {
			manyDocs = append(manyDocs, wideDoc)
		} else {
			manyDocs = append(manyDocs, bson.D{{Key: "c00", Value: i}})
		}
	}
	capped := formatMongoDocuments(manyDocs, false)
	if len(capped["columns"].([]string)) != mongoQueryMaxCols || len(capped["rows"].([][]string)) != mongoQueryMaxDocs || capped["truncated"] != true {
		t.Fatalf("cap/truncation failed: cols=%d rows=%d truncated=%v", len(capped["columns"].([]string)), len(capped["rows"].([][]string)), capped["truncated"])
	}

	// Single huge first document (64 columns * 200 KiB = 12.5 MiB > 4 MiB response cap) must be bounded to <= 4 MiB.
	chunk := strings.Repeat("文", (200<<10)/3) // ~200 KiB valid multi-byte UTF-8 per cell (<= 256 KiB cell cap)
	var hugeFirstDoc bson.D
	for i := 0; i < mongoQueryMaxCols; i++ {
		hugeFirstDoc = append(hugeFirstDoc, bson.E{Key: fmt.Sprintf("f%02d", i), Value: chunk})
	}
	hugeOut := formatMongoDocuments([]bson.D{hugeFirstDoc, {{Key: "f00", Value: "second"}}}, false)
	hugeRows := hugeOut["rows"].([][]string)
	if len(hugeRows) != 1 || hugeOut["truncated"] != true {
		t.Fatalf("huge first doc did not stop at 1 row with truncated=true: rows=%d truncated=%v", len(hugeRows), hugeOut["truncated"])
	}
	totalFirstRowBytes := 0
	for _, cell := range hugeRows[0] {
		totalFirstRowBytes += len(cell)
	}
	if totalFirstRowBytes > mongoResponseMaxBytes {
		t.Fatalf("first row total bytes %d exceeded 4 MiB cap (%d)", totalFirstRowBytes, mongoResponseMaxBytes)
	}
	if hugeRows[0][len(hugeRows[0])-1] != "…" {
		t.Fatalf("trailing overflow column should be truncated to ellipsis, got len=%d", len(hugeRows[0][len(hugeRows[0])-1]))
	}
}

type mockMongoState struct {
	mu          sync.Mutex
	saslDBs     []string
	getMores    int
	killCursors int
}

func startMockMongoServer(t *testing.T) (int, *mockMongoState) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	state := &mockMongoState{}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveMockMongoConn(conn, state)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, state
}

func serveMockMongoConn(conn net.Conn, state *mockMongoState) {
	defer conn.Close()
	for {
		var hdr [16]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		msgLen := int(binary.LittleEndian.Uint32(hdr[0:4]))
		reqID := binary.LittleEndian.Uint32(hdr[4:8])
		opCode := binary.LittleEndian.Uint32(hdr[12:16])
		if msgLen < 16 || msgLen > 4<<20 {
			return
		}
		body := make([]byte, msgLen-16)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		var cmd bson.D
		switch opCode {
		case 2004: // OP_QUERY (initial handshake)
			// flags(4) + cstring + skip(4) + return(4) + bson
			idx := 4
			for idx < len(body) && body[idx] != 0 {
				idx++
			}
			idx += 1 + 8
			if idx >= len(body) || bson.Unmarshal(body[idx:], &cmd) != nil {
				return
			}
			replyDoc := mockMongoReply(cmd, state)
			rawDoc, _ := bson.Marshal(replyDoc)
			// OP_REPLY (1): header(16) + flags(4) + cursorID(8) + startingFrom(4) + numReturned(4) + doc
			total := 16 + 20 + len(rawDoc)
			out := make([]byte, total)
			binary.LittleEndian.PutUint32(out[0:4], uint32(total))
			binary.LittleEndian.PutUint32(out[4:8], reqID+1)
			binary.LittleEndian.PutUint32(out[8:12], reqID)
			binary.LittleEndian.PutUint32(out[12:16], 1)
			binary.LittleEndian.PutUint32(out[32:36], 1)
			copy(out[36:], rawDoc)
			_, _ = conn.Write(out)
		case 2013: // OP_MSG
			// flagBits(4) + kind(1 == 0) + bson
			if len(body) < 10 || body[4] != 0 {
				return
			}
			docLen := int(binary.LittleEndian.Uint32(body[5:9]))
			if 5+docLen > len(body) || bson.Unmarshal(body[5:5+docLen], &cmd) != nil {
				return
			}
			replyDoc := mockMongoReply(cmd, state)
			rawDoc, _ := bson.Marshal(replyDoc)
			total := 16 + 4 + 1 + len(rawDoc)
			out := make([]byte, total)
			binary.LittleEndian.PutUint32(out[0:4], uint32(total))
			binary.LittleEndian.PutUint32(out[4:8], reqID+1)
			binary.LittleEndian.PutUint32(out[8:12], reqID)
			binary.LittleEndian.PutUint32(out[12:16], 2013)
			out[20] = 0
			copy(out[21:], rawDoc)
			_, _ = conn.Write(out)
		default:
			return
		}
	}
}

func mockMongoReply(cmd bson.D, state *mockMongoState) bson.D {
	if len(cmd) == 0 {
		return bson.D{{Key: "ok", Value: 0.0}, {Key: "errmsg", Value: "empty command"}}
	}
	name := strings.ToLower(cmd[0].Key)
	switch name {
	case "ismaster", "hello":
		return bson.D{
			{Key: "ismaster", Value: true},
			{Key: "helloOk", Value: true},
			{Key: "maxWireVersion", Value: int32(17)},
			{Key: "minWireVersion", Value: int32(0)},
			{Key: "ok", Value: 1.0},
		}
	case "ping":
		return bson.D{{Key: "ok", Value: 1.0}}
	case "buildinfo":
		return bson.D{{Key: "version", Value: "6.0.14"}, {Key: "ok", Value: 1.0}}
	case "listdatabases":
		return bson.D{
			{Key: "databases", Value: bson.A{
				bson.D{{Key: "name", Value: "admin"}},
				bson.D{{Key: "name", Value: "appdb"}},
			}},
			{Key: "ok", Value: 1.0},
		}
	case "listcollections":
		return bson.D{
			{Key: "cursor", Value: bson.D{
				{Key: "id", Value: int64(0)},
				{Key: "ns", Value: "appdb.$cmd.listCollections"},
				{Key: "firstBatch", Value: bson.A{
					bson.D{{Key: "name", Value: "users"}, {Key: "type", Value: "collection"}},
					bson.D{{Key: "name", Value: "orders"}, {Key: "type", Value: "collection"}},
				}},
			}},
			{Key: "ok", Value: 1.0},
		}
	case "find":
		if coll, _ := cmd[0].Value.(string); coll == "overflow_coll" {
			batch := make(bson.A, 0, mongoQueryMaxDocs+5)
			for i := 0; i < mongoQueryMaxDocs+5; i++ {
				batch = append(batch, bson.D{{Key: "_id", Value: int32(i)}, {Key: "v", Value: "x"}})
			}
			return bson.D{
				{Key: "cursor", Value: bson.D{
					{Key: "id", Value: int64(888)},
					{Key: "ns", Value: "appdb.overflow_coll"},
					{Key: "firstBatch", Value: batch},
				}},
				{Key: "ok", Value: 1.0},
			}
		}
		if coll, _ := cmd[0].Value.(string); coll == "paged_coll" {
			return bson.D{
				{Key: "cursor", Value: bson.D{
					{Key: "id", Value: int64(777)},
					{Key: "ns", Value: "appdb.paged_coll"},
					{Key: "firstBatch", Value: bson.A{
						bson.D{{Key: "_id", Value: int32(1)}, {Key: "step", Value: "first"}},
						bson.D{{Key: "_id", Value: int32(2)}, {Key: "step", Value: "second"}},
					}},
				}},
				{Key: "ok", Value: 1.0},
			}
		}
		return bson.D{
			{Key: "cursor", Value: bson.D{
				{Key: "id", Value: int64(0)},
				{Key: "ns", Value: "appdb.users"},
				{Key: "firstBatch", Value: bson.A{
					bson.D{{Key: "_id", Value: int32(1)}, {Key: "name", Value: "Alice"}},
					bson.D{{Key: "_id", Value: int32(2)}, {Key: "name", Value: "Bob"}},
				}},
			}},
			{Key: "ok", Value: 1.0},
		}
	case "getmore":
		state.mu.Lock()
		state.getMores++
		state.mu.Unlock()
		return bson.D{
			{Key: "cursor", Value: bson.D{
				{Key: "id", Value: int64(0)},
				{Key: "ns", Value: "appdb.paged_coll"},
				{Key: "nextBatch", Value: bson.A{
					bson.D{{Key: "_id", Value: int32(3)}, {Key: "step", Value: "third"}},
				}},
			}},
			{Key: "ok", Value: 1.0},
		}
	case "aggregate":
		// CountDocuments uses aggregate with $group {"_id": 1, "n": {"$sum": 1}}
		for _, e := range cmd {
			if e.Key == "pipeline" {
				if arr, ok := e.Value.(bson.A); ok {
					for _, stage := range arr {
						if sd, ok := stage.(bson.D); ok && len(sd) > 0 && (sd[0].Key == "$count" || sd[0].Key == "$group") {
							return bson.D{
								{Key: "cursor", Value: bson.D{
									{Key: "id", Value: int64(0)},
									{Key: "ns", Value: "appdb.users"},
									{Key: "firstBatch", Value: bson.A{bson.D{{Key: "n", Value: int32(2)}}}},
								}},
								{Key: "ok", Value: 1.0},
							}
						}
					}
				}
			}
		}
		return bson.D{
			{Key: "cursor", Value: bson.D{
				{Key: "id", Value: int64(0)},
				{Key: "ns", Value: "appdb.orders"},
				{Key: "firstBatch", Value: bson.A{bson.D{{Key: "_id", Value: "sum"}, {Key: "total", Value: int32(100)}}}},
			}},
			{Key: "ok", Value: 1.0},
		}
	case "killcursors":
		state.mu.Lock()
		state.killCursors++
		state.mu.Unlock()
		return bson.D{{Key: "ok", Value: 1.0}}
	case "saslstart":
		for _, e := range cmd {
			if e.Key == "$db" {
				if dbStr, ok := e.Value.(string); ok {
					state.mu.Lock()
					state.saslDBs = append(state.saslDBs, dbStr)
					state.mu.Unlock()
				}
			}
		}
		return bson.D{{Key: "ok", Value: 0.0}, {Key: "code", Value: int32(18)}, {Key: "errmsg", Value: "AuthenticationFailed"}}
	case "endsessions", "saslcontinue":
		return bson.D{{Key: "ok", Value: 0.0}, {Key: "code", Value: int32(18)}, {Key: "errmsg", Value: "AuthenticationFailed"}}
	}
	return bson.D{{Key: "ok", Value: 1.0}, {Key: "echo", Value: cmd[0].Key}}
}

func TestMongoLiveWirePingQueryAndDataRestriction(t *testing.T) {
	port, state := startMockMongoServer(t)
	m := NewDBManager(t.TempDir())
	if err := m.Set(proto.DBConn{Name: "mongo-main", Type: "mongodb", Host: "127.0.0.1", Port: port, DBName: "appdb"}); err != nil {
		t.Fatalf("Set mongodb failed: %v", err)
	}
	rev := m.List()[0].Revision

	// Ping returns version from buildInfo.
	pingOut, err := m.PingExpected("mongo-main", rev)
	if err != nil || pingOut["ok"] != true || pingOut["version"] != "6.0.14" {
		t.Fatalf("mongoPing failed: %#v %v", pingOut, err)
	}

	// Data returns explicit visual-table unsupported message; Batch returns SQL-only message.
	if _, err := m.Data(proto.DBDataPayload{Name: "mongo-main", Op: "tables", Expected: rev}); err == nil || !strings.Contains(err.Error(), "MongoDB 连接请在命令控制台执行查询") {
		t.Fatalf("mongo Data error = %v", err)
	}
	if _, err := m.QueryBatchExpected("mongo-main", `{"ping":1}`, rev); err == nil || !strings.Contains(err.Error(), "SQL") {
		t.Fatalf("mongo QueryBatch error = %v", err)
	}

	// JSON runCommand (single doc + cursor doc) and shell syntax sugar end-to-end.
	singleOut, err := m.QueryExpected("mongo-main", `{"ping": 1}`, rev)
	if err != nil || !strings.Contains(singleOut["text"].(string), `"ok"`) {
		t.Fatalf("mongo ping command failed: %#v %v", singleOut, err)
	}
	findJSON, err := m.QueryExpected("mongo-main", `{"find": "users", "filter": {}}`, rev)
	if err != nil || !reflect.DeepEqual(findJSON["columns"], []string{"_id", "name"}) || len(findJSON["rows"].([][]string)) != 2 {
		t.Fatalf("mongo JSON find failed: %#v %v", findJSON, err)
	}
	findSugar, err := m.QueryExpected("mongo-main", `db.users.find({"name": "Alice"}).limit(10)`, rev)
	if err != nil || !reflect.DeepEqual(findSugar["columns"], []string{"_id", "name"}) || len(findSugar["rows"].([][]string)) != 2 {
		t.Fatalf("mongo sugar find failed: %#v %v", findSugar, err)
	}
	countSugar, err := m.QueryExpected("mongo-main", `db.users.countDocuments({})`, rev)
	if err != nil || countSugar["rows"].([][]string)[0][0] != "2" {
		t.Fatalf("mongo countDocuments failed: %#v %v", countSugar, err)
	}
	collsOut, err := m.QueryExpected("mongo-main", `show collections`, rev)
	if err != nil || !reflect.DeepEqual(collsOut["columns"], []string{"collection"}) || len(collsOut["rows"].([][]string)) != 2 {
		t.Fatalf("mongo show collections failed: %#v %v", collsOut, err)
	}
	dbsOut, err := m.QueryExpected("mongo-main", `show dbs`, rev)
	if err != nil || !reflect.DeepEqual(dbsOut["columns"], []string{"database"}) || len(dbsOut["rows"].([][]string)) != 2 {
		t.Fatalf("mongo show dbs failed: %#v %v", dbsOut, err)
	}
	pagedJSON, err := m.QueryExpected("mongo-main", `{"find": "paged_coll"}`, rev)
	if err != nil || len(pagedJSON["rows"].([][]string)) != 3 {
		t.Fatalf("mongo getMore cursor pagination failed: %#v %v", pagedJSON, err)
	}
	overflowJSON, err := m.QueryExpected("mongo-main", `{"find": "overflow_coll"}`, rev)
	if err != nil || len(overflowJSON["rows"].([][]string)) != mongoQueryMaxDocs || overflowJSON["truncated"] != true {
		t.Fatalf("mongo overflow_coll truncation failed: %#v %v", overflowJSON, err)
	}
	overflowFind, err := m.QueryExpected("mongo-main", `db.overflow_coll.find({})`, rev)
	if err != nil || len(overflowFind["rows"].([][]string)) != mongoQueryMaxDocs || overflowFind["truncated"] != true {
		t.Fatalf("mongo overflow_coll shell find truncation failed: %#v %v", overflowFind, err)
	}

	// Auth failure tries target DB ("appdb") first and falls back to "admin", redacting password.
	authConn := proto.DBConn{Name: "mongo-auth", Type: "mongodb", Host: "127.0.0.1", Port: port, User: "app", Password: "TopSecretMongoPass!99", DBName: "appdb"}
	if err := m.Set(authConn); err != nil {
		t.Fatal(err)
	}
	authPing, err := m.Ping("mongo-auth")
	if err != nil || authPing["ok"] != false || strings.Contains(authPing["error"].(string), strconv.Quote(authConn.Password)) || strings.Contains(authPing["error"].(string), authConn.Password) {
		t.Fatalf("mongo auth failure result: %#v %v", authPing, err)
	}
	state.mu.Lock()
	gotAuthDBs := append([]string(nil), state.saslDBs...)
	gotGetMores := state.getMores
	gotKillCursors := state.killCursors
	state.mu.Unlock()
	if gotGetMores != 1 {
		t.Fatalf("expected 1 getMore command, got %d", gotGetMores)
	}
	if gotKillCursors < 2 {
		t.Fatalf("expected killCursors cleanup for both runCommand and cursor.Close, got %d", gotKillCursors)
	}
	if !reflect.DeepEqual(gotAuthDBs, []string{"appdb", "admin"}) {
		t.Fatalf("expected authSource fallback [appdb, admin], got %v", gotAuthDBs)
	}
}
