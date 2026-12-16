package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestSQLitePathValidationAndNonexistentFileProtection(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	bizDir := filepath.Join(root, "biz")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bizDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewDBManager(agentDir)

	// Create Agent config files and an internal .db file inside agentDir to verify entire dataDir protection.
	for _, cfgName := range []string{"agent.yaml", "machine_env.json"} {
		if err := os.WriteFile(filepath.Join(agentDir, cfgName), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(agentDir, "services"), 0o755); err != nil {
		t.Fatal(err)
	}
	svcCfg := filepath.Join(agentDir, "services", "app.yaml")
	if err := os.WriteFile(svcCfg, []byte("env: secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	agentInternalDB := filepath.Join(agentDir, "internal.db")
	if err := os.WriteFile(agentInternalDB, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(agentDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	agentSubDB := filepath.Join(agentDir, "sub", "nested.db")
	if err := os.WriteFile(agentSubDB, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	seedDB := filepath.Join(bizDir, "seed.db")
	if err := os.WriteFile(seedDB, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(proto.DBConn{Name: "seed", Type: "sqlite", DBName: seedDB}); err != nil {
		t.Fatalf("valid sqlite Set failed: %v", err)
	}

	symlinkToConns := filepath.Join(bizDir, "alias-conns.db")
	hasSymlinkConns := os.Symlink(m.path, symlinkToConns) == nil
	symlinkToAgentDB := filepath.Join(bizDir, "alias-internal.db")
	hasSymlinkAgentDB := os.Symlink(agentInternalDB, symlinkToAgentDB) == nil
	symlinkToAgentDir := filepath.Join(bizDir, "link-agent-dir")
	hasSymlinkAgentDir := os.Symlink(agentDir, symlinkToAgentDir) == nil
	danglingToAgent := filepath.Join(bizDir, "dangling-agent.db")
	hasDangling := os.Symlink(filepath.Join(agentDir, "future.db"), danglingToAgent) == nil

	badPaths := []string{
		"",
		"   ",
		"relative.db",
		"./relative.db",
		"../relative.db",
		bizDir + "/../escape.db",
		bizDir + "/./dot.db",
		filepath.Join(bizDir, "uri.db") + "?mode=rwc",
		filepath.Join(bizDir, "uri.db") + "#fragment",
		filepath.Join(bizDir, "bad\x00.db"),
		filepath.Join(bizDir, "bad\n.db"),
		bizDir + "/",
		bizDir + "\\",
		`\\attacker\share\a.db`,
		`\\192.168.1.9\c$\data.db`,
		`//attacker/share/a.db`,
		`\\?\C:\app\a.db`,
		m.path,
		filepath.Join(agentDir, "agent.yaml"),
		filepath.Join(agentDir, "machine_env.json"),
		svcCfg,
		agentInternalDB,
		agentSubDB,
		filepath.Join(agentDir, "nonexistent-in-agent.db"),
		filepath.Join(agentDir, "deep", "nonexistent.db"),
	}
	if hasSymlinkConns {
		badPaths = append(badPaths, symlinkToConns)
	}
	if hasSymlinkAgentDB {
		badPaths = append(badPaths, symlinkToAgentDB)
	}
	if hasSymlinkAgentDir {
		badPaths = append(badPaths,
			filepath.Join(symlinkToAgentDir, "internal.db"),
			filepath.Join(symlinkToAgentDir, "missing-via-dir-link.db"),
		)
	}
	if hasDangling {
		badPaths = append(badPaths, danglingToAgent)
	}
	for _, bad := range badPaths {
		if err := m.Set(proto.DBConn{Name: "bad", Type: "sqlite", DBName: bad}); err == nil {
			t.Errorf("Set accepted unsafe SQLite path %q", bad)
		}
	}

	// Verify file: URI encoding for both Unix and Windows paths containing spaces, %, and Chinese characters.
	gotUnixURI := buildSQLiteURI("/tmp/a b%c/数据库.db")
	wantUnixURI := "file:///tmp/a%20b%25c/%E6%95%B0%E6%8D%AE%E5%BA%93.db?mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)"
	if gotUnixURI != wantUnixURI {
		t.Fatalf("Unix SQLite URI = %q, want %q", gotUnixURI, wantUnixURI)
	}
	gotWinURI := buildSQLiteURI(`C:\app\a b%c\数据库.db`)
	wantWinURI := "file:///C:/app/a%20b%25c/%E6%95%B0%E6%8D%AE%E5%BA%93.db?mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)"
	if gotWinURI != wantWinURI {
		t.Fatalf("Windows SQLite URI = %q, want %q", gotWinURI, wantWinURI)
	}

	// Nonexistent file: Set may save the configured path outside agentDir, but Ping/Query/Batch/Data MUST NOT create an empty file.
	missingPath := filepath.Join(bizDir, "does-not-exist % space.db")
	if err := m.Set(proto.DBConn{Name: "missing", Type: "sqlite", DBName: missingPath}); err != nil {
		t.Fatalf("Set nonexistent absolute path failed: %v", err)
	}
	rev := ""
	for _, item := range m.List() {
		if item.Name == "missing" {
			rev = item.Revision
		}
	}
	pingOut, err := m.PingExpected("missing", rev)
	if err != nil || pingOut["ok"] != false || !strings.Contains(pingOut["error"].(string), "不存在") {
		t.Fatalf("Ping missing sqlite: %#v %v", pingOut, err)
	}
	if _, err := m.QueryExpected("missing", "SELECT 1", rev); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("Query missing sqlite: %v", err)
	}
	if _, err := m.QueryBatchExpected("missing", "SELECT 1; SELECT 2", rev); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("Batch missing sqlite: %v", err)
	}
	if _, err := m.Data(proto.DBDataPayload{Name: "missing", Op: "tables", Expected: rev}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("Data missing sqlite: %v", err)
	}
	if _, statErr := os.Stat(missingPath); !os.IsNotExist(statErr) {
		t.Fatalf("SQLite driver unexpectedly created missing file on disk: statErr=%v", statErr)
	}

	// Direct engine TOCTOU verification: even if os.Stat passed and the file vanished right before openSQLiteDB,
	// mode=rw (no SQLITE_OPEN_CREATE) must fail to open and NEVER create an empty file on disk.
	if sqliteDriverAvailable {
		toctouMissing := filepath.Join(bizDir, "toctou vanished % 空白.db")
		toctouURI, err := sqliteFileURI(toctouMissing)
		if err != nil {
			t.Fatalf("sqliteFileURI failed: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		db, openErr := openSQLiteDB(ctx, toctouURI)
		cancel()
		if openErr == nil {
			_ = db.Close()
			t.Fatalf("openSQLiteDB unexpectedly opened nonexistent file %q", toctouMissing)
		}
		if _, statErr := os.Stat(toctouMissing); !os.IsNotExist(statErr) {
			t.Fatalf("mode=rw failed to block SQLITE_OPEN_CREATE on nonexistent file: statErr=%v", statErr)
		}
	}

	// Directory target must be rejected as non-regular file.
	subDir := filepath.Join(bizDir, "folder.db")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(proto.DBConn{Name: "dirconn", Type: "sqlite", DBName: subDir}); err != nil {
		t.Fatal(err)
	}
	dirPing, err := m.Ping("dirconn")
	if err != nil || dirPing["ok"] != false || !strings.Contains(dirPing["error"].(string), "不是普通文件") {
		t.Fatalf("directory target not rejected: %#v %v", dirPing, err)
	}

	// 32-bit fallback header check helper tests.
	notSQLite := filepath.Join(bizDir, "plain.txt")
	if err := os.WriteFile(notSQLite, []byte("this is plain text, not SQLite format 3"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := sqlitePingHeaderOnly(proto.DBConn{Type: "sqlite", DBName: notSQLite}); out["ok"] != false {
		t.Fatalf("sqlitePingHeaderOnly accepted plain text file: %#v", out)
	}
	if out, _ := sqlitePingHeaderOnly(proto.DBConn{Type: "sqlite", DBName: seedDB}); out["ok"] != true {
		t.Fatalf("sqlitePingHeaderOnly rejected empty 0-byte sqlite file: %#v", out)
	}

	// Port proxy relay must explicitly reject sqlite connections.
	connector := &Connector{cfg: &AgentConfig{}, dbmgr: m}
	raw, _ := json.Marshal(proto.RelayPayload{ID: "r-sqlite", Service: "@db:seed"})
	if _, err := connector.handleRelay(proto.ActionRelayOpen, raw); err == nil || !strings.Contains(err.Error(), "SQLite 是本机文件数据库，不支持开启网络端口代理") {
		t.Fatalf("SQLite relay was not blocked with explicit message: %v", err)
	}
}

func TestSQLiteStatementAndEngineSecurityRestrictions(t *testing.T) {
	// 1. Statement validator works on ALL platforms (including 32-bit).
	forbiddenStmts := []string{
		`ATTACH DATABASE '/tmp/other.db' AS aux`,
		`attach '/tmp/other.db' as aux`,
		`-- leading comment` + "\n" + `/* block */ ATTACH ':memory:' AS mem`,
		`EXPLAIN ATTACH DATABASE '/tmp/other.db' AS aux`,
		`EXPLAIN QUERY PLAN ATTACH '/tmp/other.db' AS aux`,
		`SELECT 1; ATTACH DATABASE '/tmp/other.db' AS aux`,
		`DETACH DATABASE aux`,
		`detach aux`,
		`SELECT 1; DETACH aux`,
		`VACUUM INTO '/tmp/dump.db'`,
		`VACUUM main INTO '/tmp/dump.db'`,
		`VACUUM "main" INTO '/tmp/dump.db'`,
		`EXPLAIN VACUUM INTO '/tmp/dump.db'`,
		`SELECT 1; VACUUM INTO '/tmp/dump.db'`,
		`SELECT load_extension('/tmp/evil.so')`,
		`SELECT LOAD_EXTENSION('/tmp/evil.so', 'init')`,
		`SELECT "load_extension"('/tmp/evil.so')`,
		`SELECT [load_extension]('/tmp/evil.so')`,
		"SELECT `load_extension`('/tmp/evil.so')",
		`SELECT 1 WHERE load_extension('/tmp/evil.so') IS NOT NULL`,
	}
	for _, stmt := range forbiddenStmts {
		if err := validateSQLiteStatement(stmt); err == nil || !strings.Contains(err.Error(), errSQLiteForbiddenStmt) {
			t.Errorf("validateSQLiteStatement(%q) = %v, want %q", stmt, err, errSQLiteForbiddenStmt)
		}
	}
	allowedStmts := []string{
		`SELECT 'ATTACH DATABASE ''/tmp/x.db'' AS x', 'VACUUM INTO ''/tmp/y.db''', 'load_extension(''a.so'')'`,
		`-- ATTACH DATABASE '/tmp/x.db' AS x` + "\n" + `/* VACUUM INTO '/tmp/y.db' load_extension('a') */ SELECT 1`,
		`INSERT INTO orders (code, note) VALUES ('A', 'VACUUM INTO')`,
		`VACUUM`,
		`VACUUM main`,
		`SELECT attach, detach, load_extension FROM audit_table`,
	}
	for _, stmt := range allowedStmts {
		if err := validateSQLiteStatement(stmt); err != nil {
			t.Errorf("validateSQLiteStatement rejected safe SQL %q: %v", stmt, err)
		}
	}

	if !sqliteDriverAvailable {
		return
	}

	// 2. End-to-end Query/Batch rejection + C-engine SQLITE_LIMIT_ATTACHED=0 & _txlock=immediate verification.
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewDBManager(agentDir)
	bizDir := filepath.Join(root, "biz", "dir % space")
	if err := os.MkdirAll(bizDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbFile := filepath.Join(bizDir, "sec%test 数据.db")
	if err := os.WriteFile(dbFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(proto.DBConn{Name: "sec", Type: "sqlite", DBName: dbFile}); err != nil {
		t.Fatal(err)
	}
	rev := m.List()[0].Revision
	if _, err := m.QueryExpected("sec", "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)", rev); err != nil {
		t.Fatal(err)
	}

	escapeTarget := filepath.Join(bizDir, "escaped.db")
	for _, bad := range []string{
		"ATTACH DATABASE '" + escapeTarget + "' AS aux",
		"DETACH DATABASE aux",
		"VACUUM INTO '" + escapeTarget + "'",
		"SELECT load_extension('/tmp/nonexistent.so')",
	} {
		if _, err := m.QueryExpected("sec", bad, rev); err == nil || !strings.Contains(err.Error(), errSQLiteForbiddenStmt) {
			t.Fatalf("QueryExpected(%q) = %v, want %q", bad, err, errSQLiteForbiddenStmt)
		}
	}
	for _, badBatch := range []string{
		"SELECT 1; SELECT load_extension('/tmp/nonexistent.so')",
		"SELECT 1; ATTACH DATABASE '" + escapeTarget + "' AS aux",
		"SELECT 1; VACUUM INTO '" + escapeTarget + "'",
	} {
		if _, err := m.QueryBatchExpected("sec", badBatch, rev); err == nil || !strings.Contains(err.Error(), errSQLiteForbiddenStmt) {
			t.Fatalf("QueryBatchExpected(%q) = %v, want %q", badBatch, err, errSQLiteForbiddenStmt)
		}
	}

	// Direct C-kernel check: even bypassing validateSQLiteStatement, SQLITE_LIMIT_ATTACHED=0 blocks ATTACH and VACUUM INTO!
	uri, err := sqliteFileURI(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rawDB, err := openSQLiteDB(ctx, uri)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	if _, err := rawDB.ExecContext(ctx, "ATTACH DATABASE ':memory:' AS mem"); err == nil {
		t.Fatal("engine-level SQLITE_LIMIT_ATTACHED=0 did not block ATTACH DATABASE")
	}
	if _, err := rawDB.ExecContext(ctx, "VACUUM INTO '"+escapeTarget+"'"); err == nil {
		t.Fatal("engine-level SQLITE_LIMIT_ATTACHED=0 did not block VACUUM INTO")
	}
	if _, statErr := os.Stat(escapeTarget); !os.IsNotExist(statErr) {
		t.Fatalf("blocked ATTACH/VACUUM INTO still created file: %v", statErr)
	}

	// Verify _txlock=immediate: BeginTx immediately acquires the RESERVED write lock before executing any statement.
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	probeURI := strings.Replace(uri, "busy_timeout(5000)", "busy_timeout(15)", 1)
	probeDB, err := openSQLiteDB(ctx, probeURI)
	if err != nil {
		t.Fatal(err)
	}
	defer probeDB.Close()
	if _, err := probeDB.ExecContext(ctx, "BEGIN IMMEDIATE"); err == nil {
		t.Fatal("expected BEGIN IMMEDIATE on second connection to hit SQLITE_BUSY because rawDB.BeginTx uses _txlock=immediate")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteEndToEndCRUDTransactionsAndSQLData(t *testing.T) {
	if !sqliteDriverAvailable {
		t.Skip("32-bit Agent does not bundle the pure-Go SQLite query engine")
	}
	root := t.TempDir()
	agentDir := filepath.Join(root, "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewDBManager(agentDir)
	dir := filepath.Join(root, "biz", "app % data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Invalid file must fail Ping even on 64-bit engine.
	corruptPath := filepath.Join(dir, "corrupt.db")
	if err := os.WriteFile(corruptPath, []byte("not a valid sqlite database page"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(proto.DBConn{Name: "corrupt", Type: "sqlite", DBName: corruptPath}); err != nil {
		t.Fatal(err)
	}
	if out, err := m.Ping("corrupt"); err != nil || out["ok"] != false {
		t.Fatalf("corrupt SQLite file passed Ping: %#v %v", out, err)
	}

	// Path containing spaces, %, and Chinese characters.
	dbPath := filepath.Join(dir, "业务 % 数据.db")
	if err := os.WriteFile(dbPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(proto.DBConn{Name: "local-sqlite", Type: "sqlite", DBName: dbPath}); err != nil {
		t.Fatal(err)
	}
	rev := ""
	for _, c := range m.List() {
		if c.Name == "local-sqlite" {
			rev = c.Revision
		}
	}
	pingOut, err := m.PingExpected("local-sqlite", rev)
	if err != nil || pingOut["ok"] != true || !strings.HasPrefix(pingOut["version"].(string), "SQLite 3.") {
		t.Fatalf("SQLite Ping failed: %#v %v", pingOut, err)
	}

	// Create schema objects via Query.
	ddls := []string{
		`CREATE TABLE orders (
			id INTEGER PRIMARY KEY,
			code VARCHAR(32) NOT NULL,
			amount DECIMAL(10,2) NOT NULL,
			qty INT NOT NULL,
			active BOOLEAN NOT NULL DEFAULT 1,
			note TEXT,
			created_at DATETIME NOT NULL,
			tag TEXT GENERATED ALWAYS AS (code || '-TAG') VIRTUAL
		)`,
		`CREATE TABLE defaults_only (id INTEGER PRIMARY KEY, label TEXT DEFAULT 'auto')`,
		`CREATE TABLE blobs (id INTEGER PRIMARY KEY, payload BLOB, text_col TEXT)`,
		`CREATE VIEW v_orders AS SELECT id, code FROM orders`,
	}
	for _, ddl := range ddls {
		if _, err := m.QueryExpected("local-sqlite", ddl, rev); err != nil {
			t.Fatalf("DDL %s failed: %v", ddl, err)
		}
	}
	if out, _ := sqlitePingHeaderOnly(proto.DBConn{Type: "sqlite", DBName: dbPath}); out["ok"] != true {
		t.Fatalf("sqlitePingHeaderOnly rejected real SQLite 3 header: %#v", out)
	}

	// Verify QueryBatchExpected commit & rollback on failure.
	batchOK := `INSERT INTO orders (code, amount, qty, active, note, created_at) VALUES ('A01', 19.50, 2, 1, 'first', '2026-03-01 10:00:00');
	INSERT INTO orders (code, amount, qty, active, note, created_at) VALUES ('A02', 99.00, 5, 1, NULL, '2026-03-02 12:00:00');`
	if _, err := m.QueryBatchExpected("local-sqlite", batchOK, rev); err != nil {
		t.Fatalf("SQLite batch commit failed: %v", err)
	}
	batchFail := `UPDATE orders SET qty = 999 WHERE code = 'A01';
	INSERT INTO orders (code, amount, qty, active, created_at) VALUES (NULL, 1.00, 1, 1, '2026-03-03 00:00:00');`
	if _, err := m.QueryBatchExpected("local-sqlite", batchFail, rev); err == nil {
		t.Fatal("SQLite batch accepted NOT NULL violation without failing")
	}
	checkRes, err := m.QueryExpected("local-sqlite", "SELECT qty FROM orders WHERE code = 'A01'", rev)
	if err != nil || checkRes["rows"].([][]string)[0][0] != "2" {
		t.Fatalf("SQLite failed batch did not roll back earlier UPDATE: %#v %v", checkRes, err)
	}

	// SQLData: tables
	tablesOut, err := m.Data(proto.DBDataPayload{Name: "local-sqlite", Op: "tables", Expected: rev})
	if err != nil {
		t.Fatalf("SQLData tables failed: %v", err)
	}
	tables := tablesOut["tables"].([]sqlDataTable)
	if len(tables) != 4 {
		t.Fatalf("expected 4 user tables/views, got %+v", tables)
	}

	// SQLData: schema (INTEGER PRIMARY KEY HasDefault, generated column non-writable, view read-only)
	schemaOut, err := m.Data(proto.DBDataPayload{Name: "local-sqlite", Op: "schema", Table: "orders", Expected: rev})
	if err != nil || schemaOut["read_only_reason"] != "" {
		t.Fatalf("orders schema failed: %#v %v", schemaOut, err)
	}
	cols := schemaOut["columns"].([]sqlDataColumn)
	if !cols[0].PrimaryKey || !cols[0].HasDefault || !cols[0].Writable {
		t.Fatalf("INTEGER PRIMARY KEY metadata wrong: %+v", cols[0])
	}
	if !cols[len(cols)-1].Generated || cols[len(cols)-1].Writable {
		t.Fatalf("GENERATED column metadata wrong: %+v", cols[len(cols)-1])
	}
	viewSchema, err := m.Data(proto.DBDataPayload{Name: "local-sqlite", Op: "schema", Table: "v_orders", Expected: rev})
	if err != nil || viewSchema["read_only_reason"] != "视图仅支持浏览" {
		t.Fatalf("view schema should be read-only: %#v %v", viewSchema, err)
	}

	// SQLData: insert (auto-increment id + DEFAULT VALUES empty insert)
	insertOut, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "insert",
		Table:    "orders",
		Expected: rev,
		Values: map[string]*string{
			"code":       sqlString("B03"),
			"amount":     sqlString("150.75"),
			"qty":        sqlString("10"),
			"active":     sqlString("false"),
			"note":       sqlString("urgent_order!"),
			"created_at": sqlString("2026-03-05 08:30:00"),
		},
	})
	if err != nil || insertOut["affected"] != int64(1) {
		t.Fatalf("SQLite insert failed: %#v %v", insertOut, err)
	}
	if emptyIns, err := m.Data(proto.DBDataPayload{Name: "local-sqlite", Op: "insert", Table: "defaults_only", Expected: rev}); err != nil || emptyIns["affected"] != int64(1) {
		t.Fatalf("SQLite DEFAULT VALUES insert failed: %#v %v", emptyIns, err)
	}

	// SQLData: count & multi-condition / range filters
	totalOut, err := m.Data(proto.DBDataPayload{Name: "local-sqlite", Op: "count", Table: "orders", Expected: rev})
	if err != nil || totalOut["total"] != int64(3) {
		t.Fatalf("SQLite total count = %#v, err=%v", totalOut, err)
	}
	filters := []proto.DBDataFilter{
		{Column: "qty", Op: "gte", Value: "5"},
		{Column: "amount", Op: "lt", Value: "200"},
		{Column: "code", Op: "ne", Value: "A01"},
	}
	filteredCount, err := m.Data(proto.DBDataPayload{Name: "local-sqlite", Op: "count", Table: "orders", Filters: filters, Expected: rev})
	if err != nil || filteredCount["total"] != int64(2) {
		t.Fatalf("SQLite filtered count = %#v, err=%v", filteredCount, err)
	}
	startsRows, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "rows",
		Table:    "orders",
		Expected: rev,
		Filters: []proto.DBDataFilter{
			{Column: "code", Op: "starts_with", Value: "B"},
			{Column: "note", Op: "ends_with", Value: "order!"},
			{Column: "note", Op: "not_null"},
		},
	})
	if err != nil {
		t.Fatalf("SQLite filtered rows failed: %v", err)
	}
	gotRows := startsRows["rows"].([]sqlDataRow)
	if len(gotRows) != 1 || *gotRows[0].Values["code"] != "B03" || *gotRows[0].Values["tag"] != "B03-TAG" || gotRows[0].RowToken == "" {
		t.Fatalf("SQLite filtered rows mismatch: %+v", gotRows)
	}

	// SQLData: snapshot conflict detection + update + delete
	staleToken := gotRows[0].RowToken
	if _, err := m.QueryExpected("local-sqlite", "UPDATE orders SET qty = 11 WHERE code = 'B03'", rev); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "update",
		Table:    "orders",
		Expected: rev,
		RowToken: staleToken,
		Values:   map[string]*string{"qty": sqlString("12")},
	}); err == nil || !strings.Contains(err.Error(), "已被其他操作修改") {
		t.Fatalf("stale snapshot was not rejected: %v", err)
	}

	freshRows, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "rows",
		Table:    "orders",
		Expected: rev,
		Filters:  []proto.DBDataFilter{{Column: "code", Op: "eq", Value: "B03"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	freshToken := freshRows["rows"].([]sqlDataRow)[0].RowToken
	updOut, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "update",
		Table:    "orders",
		Expected: rev,
		RowToken: freshToken,
		Values:   map[string]*string{"qty": sqlString("25"), "note": sqlString("updated")},
	})
	if err != nil || updOut["affected"] != int64(1) {
		t.Fatalf("SQLite update failed: %#v %v", updOut, err)
	}

	afterUpd, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "rows",
		Table:    "orders",
		Expected: rev,
		Filters:  []proto.DBDataFilter{{Column: "code", Op: "eq", Value: "B03"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	updatedRow := afterUpd["rows"].([]sqlDataRow)[0]
	if *updatedRow.Values["qty"] != "25" || *updatedRow.Values["note"] != "updated" {
		t.Fatalf("SQLite updated values mismatch: %+v", updatedRow.Values)
	}
	delOut, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "delete",
		Table:    "orders",
		Expected: rev,
		RowToken: updatedRow.RowToken,
	})
	if err != nil || delOut["affected"] != int64(1) {
		t.Fatalf("SQLite delete failed: %#v %v", delOut, err)
	}
	afterDelCount, err := m.Data(proto.DBDataPayload{Name: "local-sqlite", Op: "count", Table: "orders", Expected: rev})
	if err != nil || afterDelCount["total"] != int64(2) {
		t.Fatalf("SQLite count after delete = %#v, %v", afterDelCount, err)
	}

	// Dynamic BLOB stored inside a TEXT column must mark the row read-only without NUL truncation.
	if _, err := m.QueryExpected("local-sqlite", "INSERT INTO orders (code, amount, qty, active, note, created_at) VALUES ('BLOB_TEXT', 1.00, 1, 1, X'410042', '2026-03-06 00:00:00')", rev); err != nil {
		t.Fatal(err)
	}
	blobTextRows, err := m.Data(proto.DBDataPayload{
		Name:     "local-sqlite",
		Op:       "rows",
		Table:    "orders",
		Expected: rev,
		Filters:  []proto.DBDataFilter{{Column: "code", Op: "eq", Value: "BLOB_TEXT"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	btRow := blobTextRows["rows"].([]sqlDataRow)[0]
	if btRow.RowToken != "" || btRow.ReadOnlyReason == "" {
		t.Fatalf("dynamic BLOB in TEXT column received an editable RowToken: %+v", btRow)
	}
}
