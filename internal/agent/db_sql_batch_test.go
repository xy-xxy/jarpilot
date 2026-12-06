package agent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"jarpilot/internal/proto"
)

func TestPrepareSQLBatch(t *testing.T) {
	statements, err := prepareSQLBatch("mysql", "-- first; comment\nUPDATE items SET name='a;''b'; /* between; */ SELECT `odd;name` FROM items; # tail")
	if err != nil || len(statements) != 2 || !strings.Contains(statements[0], "'a;''b'") || !strings.Contains(statements[1], "`odd;name`") {
		t.Fatalf("split SQL: %#v, %v", statements, err)
	}
	for _, script := range []string{
		"UPDATE items SET value=1; CREATE TABLE test(id INT)",
		"UPDATE items SET value=1; COMMIT",
		"UPDATE items SET value=1; /*!50000 COMMIT */ SELECT 1",
		"UPDATE items SET value=1; BEGIN UPDATE items SET value=2; END;",
		"UPDATE items SET value='unterminated; SELECT 1",
	} {
		if _, err := prepareSQLBatch("mysql", script); err == nil {
			t.Errorf("unsafe batch accepted: %q", script)
		}
	}
}

type batchTestState struct {
	sync.Mutex
	value int64
}

type batchTestConnector struct{ state *batchTestState }

func (c batchTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &batchTestConn{state: c.state}, nil
}
func (c batchTestConnector) Driver() driver.Driver { return batchTestDriver{c.state} }

type batchTestDriver struct{ state *batchTestState }

func (d batchTestDriver) Open(string) (driver.Conn, error) {
	return &batchTestConn{state: d.state}, nil
}

type batchTestConn struct {
	state *batchTestState
	tx    *batchTestTx
}

func (c *batchTestConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (c *batchTestConn) Close() error { return nil }
func (c *batchTestConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *batchTestConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.state.Lock()
	value := c.state.value
	c.state.Unlock()
	c.tx = &batchTestTx{conn: c, pending: value}
	return c.tx, nil
}
func (c *batchTestConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "FAIL") {
		return nil, errors.New("intentional SQL failure")
	}
	if c.tx == nil || !strings.HasPrefix(strings.TrimSpace(query), "UPDATE") {
		return nil, errors.New("unexpected exec")
	}
	c.tx.pending++
	return driver.RowsAffected(1), nil
}
func (c *batchTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.tx == nil || !strings.HasPrefix(strings.TrimSpace(query), "SELECT") {
		return nil, errors.New("unexpected query")
	}
	return &batchTestRows{value: c.tx.pending}, nil
}

type batchTestTx struct {
	conn    *batchTestConn
	pending int64
}

func (tx *batchTestTx) Commit() error {
	tx.conn.state.Lock()
	tx.conn.state.value = tx.pending
	tx.conn.state.Unlock()
	tx.conn.tx = nil
	return nil
}
func (tx *batchTestTx) Rollback() error { tx.conn.tx = nil; return nil }

type batchTestRows struct {
	value int64
	read  bool
}

func (*batchTestRows) Columns() []string { return []string{"value"} }
func (*batchTestRows) Close() error      { return nil }
func (r *batchTestRows) Next(dest []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	dest[0] = r.value
	return nil
}

func TestRunSQLBatchRollsBackOnFailure(t *testing.T) {
	state := &batchTestState{}
	db := sql.OpenDB(batchTestConnector{state})
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := runSQLBatch(context.Background(), db, "mysql", []string{"UPDATE items SET value=value+1", "UPDATE FAIL"}); err == nil || !strings.Contains(err.Error(), "第 2 条 SQL 失败，前 1 条已回滚") {
		t.Fatalf("missing rollback error: %v", err)
	}
	if state.value != 0 {
		t.Fatalf("failed batch committed value %d", state.value)
	}
	result, err := runSQLBatch(context.Background(), db, "mysql", []string{"UPDATE items SET value=value+1", "SELECT value FROM items"})
	if err != nil {
		t.Fatal(err)
	}
	if state.value != 1 || len(result["results"].([]map[string]any)) != 2 {
		t.Fatalf("successful batch: value %d, result %#v", state.value, result)
	}
}

func TestPrepareAndRunLargeSQLBatchLimits(t *testing.T) {
	padding := " /* " + strings.Repeat("p", 820) + " */"
	var b strings.Builder
	for i := 0; i < 149; i++ {
		b.WriteString("UPDATE items SET value=value+1")
		b.WriteString(padding)
		b.WriteString(";\n")
	}
	b.WriteString("SELECT value FROM items" + padding + ";")
	script := b.String()
	if len(script) <= 120<<10 {
		t.Fatalf("expected script > 120 KiB, got %d", len(script))
	}
	statements, err := prepareSQLBatch("mysql", script)
	if err != nil || len(statements) != 150 {
		t.Fatalf("prepare 150-statement 120KiB batch: len=%d err=%v", len(statements), err)
	}

	state := &batchTestState{}
	db := sql.OpenDB(batchTestConnector{state})
	defer db.Close()
	db.SetMaxOpenConns(1)
	result, err := runSQLBatch(context.Background(), db, "mysql", statements)
	if err != nil {
		t.Fatalf("run 150-statement batch: %v", err)
	}
	if state.value != 149 || len(result["results"].([]map[string]any)) != 150 {
		t.Fatalf("batch state=%d results=%d", state.value, len(result["results"].([]map[string]any)))
	}

	tooMany := strings.Repeat("SELECT 1; ", 201)
	if _, err := prepareSQLBatch("mysql", tooMany); err == nil || !strings.Contains(err.Error(), "2–200") {
		t.Fatalf("201 statements error = %v, want 2–200 limit", err)
	}

	oversized := "SELECT '" + strings.Repeat("x", sqlBatchMaxBytes) + "'; SELECT 1;"
	if _, err := prepareSQLBatch("mysql", oversized); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("oversized (>1 MiB) batch error = %v, want 1 MiB limit", err)
	}
}

func TestSQLDriverAndQueryTimeouts(t *testing.T) {
	conn := proto.DBConn{Type: "mysql", Host: "127.0.0.1", Port: 3306, User: "root", Password: "secret", DBName: "app"}

	defaultCfg, err := mysql.ParseDSN(mysqlDSN(conn, sqlDefaultIOTimeout))
	if err != nil {
		t.Fatalf("parse default mysql DSN: %v", err)
	}
	if defaultCfg.ReadTimeout != 15*time.Second || defaultCfg.WriteTimeout != 15*time.Second {
		t.Fatalf("default mysql Read/WriteTimeout = %v/%v, want 15s/15s", defaultCfg.ReadTimeout, defaultCfg.WriteTimeout)
	}

	singleCfg, err := mysql.ParseDSN(mysqlDSN(conn, sqlSingleIOTimeout))
	if err != nil {
		t.Fatalf("parse single-query mysql DSN: %v", err)
	}
	if sqlSingleTimeout < 55*time.Second || singleCfg.ReadTimeout < 55*time.Second || singleCfg.WriteTimeout < 55*time.Second || singleCfg.ReadTimeout <= sqlSingleTimeout {
		t.Fatalf("single SQL timeouts: ctx=%v read=%v write=%v", sqlSingleTimeout, singleCfg.ReadTimeout, singleCfg.WriteTimeout)
	}

	batchCfg, err := mysql.ParseDSN(mysqlDSN(conn, sqlBatchIOTimeout))
	if err != nil {
		t.Fatalf("parse batch mysql DSN: %v", err)
	}
	if sqlBatchTimeout < 180*time.Second || batchCfg.ReadTimeout < 180*time.Second || batchCfg.WriteTimeout < 180*time.Second || batchCfg.ReadTimeout <= sqlBatchTimeout {
		t.Fatalf("batch SQL timeouts: ctx=%v read=%v write=%v", sqlBatchTimeout, batchCfg.ReadTimeout, batchCfg.WriteTimeout)
	}

	dmConn := proto.DBConn{Type: "dm", Host: "127.0.0.1", Port: 5236, User: "SYSDBA", Password: "p?socketTimeout=15", DBName: "APP"}
	if got := dmDSNWithTimeout(dmConn, sqlDefaultIOTimeout); !strings.Contains(got, "socketTimeout=15") {
		t.Fatalf("default dmDSNWithTimeout = %q", got)
	}
	if got := dmDSNWithTimeout(dmConn, sqlBatchIOTimeout); !strings.Contains(got, "socketTimeout=190") || (!strings.Contains(got, "p?socketTimeout=15@") && !strings.Contains(got, "p%3FsocketTimeout%3D15@")) {
		t.Fatalf("batch dmDSNWithTimeout corrupted password or missed socketTimeout=190: %q", got)
	}
}
