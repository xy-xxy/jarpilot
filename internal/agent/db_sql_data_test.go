package agent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	goora "github.com/sijms/go-ora/v2"
	"jarpilot/internal/proto"
)

type sqlDataTestStep struct {
	kind, contains string
	args           []any
	columns        []string
	rows           [][]driver.Value
	affected       int64
	err            error
}
type sqlDataTestScript struct {
	mu      sync.Mutex
	steps   []sqlDataTestStep
	failure error
}

var sqlDataTestScripts sync.Map
var sqlDataTestSequence uint64

type sqlDataTestDriver struct{}
type sqlDataTestConn struct{ script *sqlDataTestScript }
type sqlDataTestTx struct{ script *sqlDataTestScript }
type sqlDataTestRows struct {
	columns  []string
	rows     [][]driver.Value
	position int
}

func init() { sql.Register("jarpilot-sql-data-test", sqlDataTestDriver{}) }
func (sqlDataTestDriver) Open(name string) (driver.Conn, error) {
	script, ok := sqlDataTestScripts.Load(name)
	if !ok {
		return nil, fmt.Errorf("unknown SQL test script")
	}
	return &sqlDataTestConn{script.(*sqlDataTestScript)}, nil
}
func (s *sqlDataTestScript) take(kind, query string, args []driver.NamedValue) (sqlDataTestStep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steps) == 0 {
		s.failure = fmt.Errorf("unexpected %s: %s", kind, query)
		return sqlDataTestStep{}, s.failure
	}
	step := s.steps[0]
	s.steps = s.steps[1:]
	values := make([]any, len(args))
	for i, arg := range args {
		values[i] = arg.Value
	}
	if step.kind != kind || (step.contains != "" && !strings.Contains(query, step.contains)) || (step.args != nil && !reflect.DeepEqual(step.args, values)) {
		s.failure = fmt.Errorf("wanted %s %q args=%#v; got %s %q args=%#v", step.kind, step.contains, step.args, kind, query, values)
		return step, s.failure
	}
	return step, step.err
}
func (c *sqlDataTestConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("unexpected Prepare")
}
func (c *sqlDataTestConn) Close() error { return nil }
func (c *sqlDataTestConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *sqlDataTestConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	_, err := c.script.take("begin", "", nil)
	return &sqlDataTestTx{c.script}, err
}
func (c *sqlDataTestConn) CheckNamedValue(*driver.NamedValue) error { return nil }
func (c *sqlDataTestConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	step, err := c.script.take("query", q, args)
	if err != nil {
		return nil, err
	}
	return &sqlDataTestRows{columns: step.columns, rows: step.rows}, nil
}
func (c *sqlDataTestConn) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	step, err := c.script.take("exec", q, args)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(step.affected), nil
}
func (tx *sqlDataTestTx) Commit() error      { _, err := tx.script.take("commit", "", nil); return err }
func (tx *sqlDataTestTx) Rollback() error    { _, err := tx.script.take("rollback", "", nil); return err }
func (r *sqlDataTestRows) Columns() []string { return r.columns }
func (r *sqlDataTestRows) Close() error      { return nil }
func (r *sqlDataTestRows) Next(dest []driver.Value) error {
	if r.position >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.position])
	r.position++
	return nil
}

func sqlDataTestOpen(t *testing.T, steps ...sqlDataTestStep) (*sql.Conn, *sqlDataTestScript) {
	t.Helper()
	name := fmt.Sprint(atomic.AddUint64(&sqlDataTestSequence, 1))
	script := &sqlDataTestScript{steps: steps}
	sqlDataTestScripts.Store(name, script)
	db, err := sql.Open("jarpilot-sql-data-test", name)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Close()
		db.Close()
		sqlDataTestScripts.Delete(name)
		script.mu.Lock()
		defer script.mu.Unlock()
		if script.failure != nil {
			t.Error(script.failure)
		}
		if len(script.steps) != 0 {
			t.Errorf("%d unused SQL steps, next=%s", len(script.steps), script.steps[0].kind)
		}
	})
	return conn, script
}
func sqlString(value string) *string { return &value }
func sqlDataTestManager(t *testing.T, dialect string) (*DBManager, proto.DBConn, string) {
	t.Helper()
	m := NewDBManager(t.TempDir())
	c := proto.DBConn{Name: "data", Type: dialect, Host: "127.0.0.1", Port: 3306, User: "test", Password: "password-for-tests", DBName: "test"}
	if err := m.Set(c); err != nil {
		t.Fatal(err)
	}
	c, revision, err := m.getDataConn(c.Name, "", false)
	if err != nil {
		t.Fatal(err)
	}
	return m, c, revision
}
func sqlDataTestSchema(dialect string) sqlDataSchema {
	s := sqlDataSchema{Table: sqlDataTable{Name: "items", Type: "BASE TABLE", engine: "InnoDB"}, PrimaryKey: []string{"tenant", "id"}, Columns: []sqlDataColumn{
		{Name: "id", DataType: "bigint unsigned", PrimaryKey: true, Generated: true, HasDefault: true, kind: "integer", baseType: "bigint"},
		{Name: "tenant", DataType: "varchar(32)", PrimaryKey: true, Writable: true, kind: "text", baseType: "varchar", maxChars: 32},
		{Name: "note", DataType: "varchar(255)", Nullable: true, Writable: true, kind: "text", baseType: "varchar", maxChars: 255},
		{Name: "amount", DataType: "decimal(30,0)", Nullable: true, Writable: true, kind: "number", baseType: "decimal"},
	}}
	if dialect == "oracle" {
		s.Table.Type, s.Table.engine = "TABLE", "N"
		for i := range s.Columns {
			col := &s.Columns[i]
			if col.kind == "integer" || col.kind == "number" {
				col.DataType, col.baseType, col.kind = "NUMBER", "number", "number"
				col.Generated, col.HasDefault, col.Writable = false, false, true
			} else {
				col.DataType, col.baseType = "VARCHAR2", "varchar2"
			}
		}
	}
	return s
}
func sqlDataMetadataSteps(dialect string, s sqlDataSchema) []sqlDataTestStep {
	catalog, columns, keys := "INFORMATION_SCHEMA.TABLES", "INFORMATION_SCHEMA.COLUMNS", "INFORMATION_SCHEMA.KEY_COLUMN_USAGE"
	columnNames := []string{"name", "type", "full_type", "nullable", "default", "extra", "length"}
	if dialect == "oracle" {
		catalog, columns, keys = "USER_OBJECTS", "USER_TAB_COLS", "USER_CONSTRAINTS"
		columnNames = []string{"name", "type", "nullable", "default", "virtual", "length"}
	}
	values := [][]driver.Value{}
	for _, col := range s.Columns {
		nullable, extra := "NO", ""
		if col.Nullable {
			nullable = "YES"
		}
		var def driver.Value
		if col.Generated {
			if col.PrimaryKey {
				extra = "auto_increment"
			} else {
				extra = "VIRTUAL GENERATED"
			}
		} else if col.HasDefault {
			def = "default"
		}
		if dialect == "oracle" {
			nullable = "N"
			if col.Nullable {
				nullable = "Y"
			}
			extra = "NO"
			if col.Generated {
				extra = "YES"
			}
			values = append(values, []driver.Value{col.Name, col.DataType, nullable, def, extra, col.maxChars})
		} else {
			values = append(values, []driver.Value{col.Name, col.baseType, col.DataType, nullable, def, extra, col.maxChars})
		}
	}
	pk := [][]driver.Value{}
	for _, key := range s.PrimaryKey {
		pk = append(pk, []driver.Value{key})
	}
	return []sqlDataTestStep{{kind: "query", contains: catalog, args: []any{s.Table.Name}, columns: []string{"name", "type", "engine"}, rows: [][]driver.Value{{s.Table.Name, s.Table.Type, s.Table.engine}}}, {kind: "query", contains: columns, args: []any{s.Table.Name}, columns: columnNames, rows: values}, {kind: "query", contains: keys, args: []any{s.Table.Name}, columns: []string{"key"}, rows: pk}}
}
func sqlDataRowStep(dialect string, values ...[]driver.Value) sqlDataTestStep {
	columns := []string{"id", "tenant", "note", "amount"}
	if dialect == "oracle" {
		columns = append(columns, "page")
	}
	return sqlDataTestStep{kind: "query", contains: "SELECT", columns: columns, rows: values}
}
func sqlDataWritePrefix(dialect string) []sqlDataTestStep {
	steps := []sqlDataTestStep{}
	if isMySQLFamily(dialect) {
		steps = append(steps, sqlDataTestStep{kind: "exec", contains: "STRICT_ALL_TABLES"})
	}
	return append(steps, sqlDataTestStep{kind: "begin"})
}

func TestSQLDataRowsPreserveIntegersNullAndIssueTokens(t *testing.T) {
	for _, dialect := range []string{"mysql", "oracle"} {
		t.Run(dialect, func(t *testing.T) {
			m, c, rev := sqlDataTestManager(t, dialect)
			schema := sqlDataTestSchema(dialect)
			row := []driver.Value{[]byte("9007199254740993"), "tenant", "", nil}
			if dialect == "oracle" {
				row = append(row, int64(1))
			}
			steps := append(sqlDataMetadataSteps(dialect, schema), sqlDataRowStep(dialect, row))
			conn, _ := sqlDataTestOpen(t, steps...)
			out, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "rows", Table: "items", Limit: 2})
			if err != nil {
				t.Fatal(err)
			}
			rows := out["rows"].([]sqlDataRow)
			if len(rows) != 1 || rows[0].RowToken == "" || *rows[0].Values["id"] != "9007199254740993" || *rows[0].Values["note"] != "" || rows[0].Values["amount"] != nil {
				t.Fatalf("row representation lost precision/NULL: %#v", rows)
			}
			if out["next_offset"] != 1 || out["has_more"] != false || out["expected"] != rev {
				t.Fatalf("pagination/revision=%#v", out)
			}
			cached, err := m.takeDBDataToken(rows[0].RowToken, c.Name, rev, "sql-row", "items")
			if err != nil {
				t.Fatal(err)
			}
			*rows[0].Values["id"] = "tampered response"
			if *cached.(sqlRowSnapshot).Values["id"] != "9007199254740993" {
				t.Fatal("response exposed mutable token snapshot")
			}
		})
	}
}

func TestSQLDataUpdateUsesCompositeKeyAndCommitsExactlyOne(t *testing.T) {
	m, c, rev := sqlDataTestManager(t, "mysql")
	schema := sqlDataTestSchema("mysql")
	old := []driver.Value{"18446744073709551615", "tenant", nil, "12345678901234567890"}
	steps := append(sqlDataMetadataSteps("mysql", schema), sqlDataRowStep("mysql", old))
	steps = append(steps, sqlDataWritePrefix("mysql")...)
	steps = append(steps, sqlDataMetadataSteps("mysql", schema)...)
	locked := sqlDataRowStep("mysql", old)
	locked.contains = "WHERE `tenant`=? AND `id`=? FOR UPDATE"
	locked.args = []any{"tenant", "18446744073709551615"}
	steps = append(steps, locked)
	steps = append(steps, sqlDataTestStep{kind: "exec", contains: "UPDATE `items` SET `note`=? WHERE `tenant`=? AND `id`=?", args: []any{"", "tenant", "18446744073709551615"}, affected: 1}, sqlDataTestStep{kind: "commit"})
	conn, _ := sqlDataTestOpen(t, steps...)
	read, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "rows", Table: "items"})
	if err != nil {
		t.Fatal(err)
	}
	token := read["rows"].([]sqlDataRow)[0].RowToken
	p := proto.DBDataPayload{Op: "update", Table: "items", RowToken: token, Values: map[string]*string{"note": sqlString("")}}
	out, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, p)
	if err != nil || out["affected"] != int64(1) {
		t.Fatalf("update=%#v %v", out, err)
	}
	if _, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, p); err == nil {
		t.Fatal("row token replay was accepted")
	}
}

func TestSQLDataMutationFailuresRollbackAndConsumeSnapshot(t *testing.T) {
	for _, kind := range []string{"changed", "removed", "multiple", "schema", "exec", "affected-zero", "affected-many", "pk-write", "generated", "unknown", "null"} {
		t.Run(kind, func(t *testing.T) {
			m, c, rev := sqlDataTestManager(t, "mysql")
			schema := sqlDataTestSchema("mysql")
			old := []driver.Value{"1", "tenant", nil, "123"}
			steps := append(sqlDataMetadataSteps("mysql", schema), sqlDataRowStep("mysql", old))
			steps = append(steps, sqlDataWritePrefix("mysql")...)
			fresh := schema
			fresh.Columns = append([]sqlDataColumn{}, schema.Columns...)
			if kind == "schema" {
				fresh.Columns[2].DataType = "varchar(128)"
			}
			steps = append(steps, sqlDataMetadataSteps("mysql", fresh)...)
			if kind != "schema" {
				rows := [][]driver.Value{old}
				if kind == "changed" {
					rows = [][]driver.Value{{"1", "tenant", "concurrent", "123"}}
				}
				if kind == "removed" {
					rows = nil
				}
				if kind == "multiple" {
					rows = append(rows, old)
				}
				step := sqlDataRowStep("mysql", rows...)
				step.contains = "FOR UPDATE"
				steps = append(steps, step)
			}
			if kind == "exec" {
				steps = append(steps, sqlDataTestStep{kind: "exec", contains: "UPDATE", err: errors.New("database rejects update")})
			}
			if kind == "affected-zero" || kind == "affected-many" {
				affected := int64(0)
				if kind == "affected-many" {
					affected = 2
				}
				steps = append(steps, sqlDataTestStep{kind: "exec", contains: "UPDATE", affected: affected})
			}
			steps = append(steps, sqlDataTestStep{kind: "rollback"})
			conn, _ := sqlDataTestOpen(t, steps...)
			read, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "rows", Table: "items"})
			if err != nil {
				t.Fatal(err)
			}
			token := read["rows"].([]sqlDataRow)[0].RowToken
			values := map[string]*string{"note": sqlString("new")}
			switch kind {
			case "pk-write":
				values = map[string]*string{"tenant": sqlString("other")}
			case "generated":
				values = map[string]*string{"id": sqlString("2")}
			case "unknown":
				values = map[string]*string{"note = NULL --": sqlString("x")}
			case "null":
				values = map[string]*string{"tenant": nil}
			}
			if _, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "update", Table: "items", RowToken: token, Values: values}); err == nil {
				t.Fatal("unsafe/failed mutation committed")
			}
			if _, err := m.takeDBDataToken(token, c.Name, rev, "sql-row", "items"); err == nil {
				t.Fatal("failed mutation left replayable token")
			}
		})
	}
}

func TestSQLDataInsertAndDeleteTransactionPaths(t *testing.T) {
	for _, dialect := range []string{"mysql", "oracle"} {
		t.Run(dialect, func(t *testing.T) {
			m, c, rev := sqlDataTestManager(t, dialect)
			schema := sqlDataTestSchema(dialect)
			steps := sqlDataWritePrefix(dialect)
			steps = append(steps, sqlDataMetadataSteps(dialect, schema)...)
			steps = append(steps, sqlDataTestStep{kind: "exec", contains: "INSERT INTO", affected: 1}, sqlDataTestStep{kind: "commit"})
			readRow := []driver.Value{"9007199254740993", "tenant", nil, "12345678901234567890"}
			pagedRow := append([]driver.Value{}, readRow...)
			if dialect == "oracle" {
				pagedRow = append(pagedRow, int64(1))
			}
			steps = append(steps, sqlDataMetadataSteps(dialect, schema)...)
			steps = append(steps, sqlDataRowStep(dialect, pagedRow))
			steps = append(steps, sqlDataWritePrefix(dialect)...)
			steps = append(steps, sqlDataMetadataSteps(dialect, schema)...)
			locked := sqlDataRowStep("mysql", readRow)
			locked.contains = "FOR UPDATE"
			steps = append(steps, locked, sqlDataTestStep{kind: "exec", contains: "DELETE FROM", affected: 1}, sqlDataTestStep{kind: "commit"})
			conn, _ := sqlDataTestOpen(t, steps...)
			values := map[string]*string{"tenant": sqlString("tenant"), "note": nil, "amount": sqlString("12345678901234567890")}
			if out, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "insert", Table: "items", Values: values}); err != nil || out["affected"] != int64(1) {
				t.Fatalf("insert=%#v %v", out, err)
			}
			read, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "rows", Table: "items"})
			if err != nil {
				t.Fatal(err)
			}
			token := read["rows"].([]sqlDataRow)[0].RowToken
			if out, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "delete", Table: "items", RowToken: token}); err != nil || out["affected"] != int64(1) {
				t.Fatalf("delete=%#v %v", out, err)
			}
		})
	}
}

func TestSQLDataReadonlyAndTruncatedRowsNeverGetMutationTokens(t *testing.T) {
	for _, kind := range []string{"no-key", "view", "myisam", "binary", "truncated", "invalid-utf8"} {
		t.Run(kind, func(t *testing.T) {
			m, c, rev := sqlDataTestManager(t, "mysql")
			schema := sqlDataTestSchema("mysql")
			row := []driver.Value{"1", "tenant", "text", "1"}
			switch kind {
			case "no-key":
				schema.PrimaryKey = nil
			case "view":
				schema.Table.Type = "VIEW"
				schema.Table.engine = ""
				schema.PrimaryKey = nil
			case "myisam":
				schema.Table.engine = "MyISAM"
			case "binary":
				schema.Columns[2].DataType = "blob"
				schema.Columns[2].baseType = "blob"
				row[2] = "[binary]"
			case "truncated":
				schema.Columns[2].DataType = "text"
				schema.Columns[2].baseType = "text"
				row[2] = strings.Repeat("x", sqlDataCellMax+1)
			case "invalid-utf8":
				row[2] = []byte{0xff}
			}
			steps := append(sqlDataMetadataSteps("mysql", schema), sqlDataRowStep("mysql", row))
			conn, _ := sqlDataTestOpen(t, steps...)
			out, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "rows", Table: "items"})
			if err != nil {
				t.Fatal(err)
			}
			data := out["rows"].([]sqlDataRow)
			if len(data) != 1 || data[0].RowToken != "" || data[0].ReadOnlyReason == "" {
				t.Fatalf("unsafe row got edit token: %#v", data)
			}
			if kind == "truncated" && !data[0].Truncated {
				t.Fatal("truncation not reported")
			}
		})
	}
}

func TestSQLDataSQLFragmentsAreWhitelistedAndValuesBound(t *testing.T) {
	schema := sqlDataTestSchema("mysql")
	schema.Table.Name = "odd`table"
	p := proto.DBDataPayload{FilterColumn: "note", FilterOp: "contains", FilterValue: "x%' OR 1=1 --_!", SortColumn: "amount", SortDesc: true, Offset: 4}
	query, args, err := sqlDataRowsQuery("mysql", schema, p, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, "`odd``table`") || strings.Contains(query, p.FilterValue) || !strings.Contains(query, "LIKE ? ESCAPE '!'") || !strings.Contains(query, "`amount` DESC, `tenant` ASC, `id` ASC") || !reflect.DeepEqual(args, []any{"%x!%' OR 1=1 --!_!!%", 11, 4}) {
		t.Fatalf("unsafe query: %s %#v", query, args)
	}
	for _, bad := range []proto.DBDataPayload{{FilterColumn: "note OR 1=1"}, {SortColumn: "note DESC; DROP TABLE items"}, {FilterColumn: "amount", FilterOp: "contains", FilterValue: "1"}, {FilterColumn: "note", FilterOp: "raw"}, {FilterOp: "contains"}} {
		if _, _, err := sqlDataRowsQuery("mysql", schema, bad, 10); err == nil {
			t.Fatalf("accepted SQL fragment: %#v", bad)
		}
	}
	if query, _, err := sqlDataRowsQuery("mysql", schema, proto.DBDataPayload{FilterOp: "eq"}, 10); err != nil || strings.Contains(query, " WHERE ") {
		t.Fatalf("default filter with no selected column should not filter: %s %v", query, err)
	}
	query, args, err = sqlDataRowsQuery("mysql", schema, proto.DBDataPayload{FilterColumn: "note", FilterOp: "is_null"}, 10)
	if err != nil || !strings.Contains(query, "`note` IS NULL") || len(args) != 2 {
		t.Fatalf("NULL predicate: %s %#v %v", query, args, err)
	}
	values := map[string]*string{"note": sqlString("'); DROP TABLE items; --"), "amount": nil, "tenant": sqlString("")}
	if query, args, err = sqlDataMutationQuery("mysql", schema, proto.DBDataPayload{Op: "insert", Values: values}, nil); err != nil || strings.Contains(query, *values["note"]) || !reflect.DeepEqual(args, []any{nil, *values["note"], ""}) {
		t.Fatalf("insert did not preserve bound empty/NULL values: %s %#v %v", query, args, err)
	}
}

func TestSQLDataBindExactNumbersEmptyAndNull(t *testing.T) {
	mysql := sqlDataTestSchema("mysql")
	integer := mysql.Columns[0]
	for _, value := range []string{"9007199254740993", "18446744073709551615"} {
		v, bind, err := sqlDataBind("mysql", integer, &value, 1)
		if err != nil || v != value || bind != "?" {
			t.Fatalf("integer lost precision: %#v %s %v", v, bind, err)
		}
	}
	for _, value := range []string{"18446744073709551616", "-1", "1.5", "1 OR 1=1"} {
		if _, _, err := sqlDataBind("mysql", integer, &value, 1); err == nil {
			t.Fatalf("invalid unsigned integer accepted: %s", value)
		}
	}
	text := mysql.Columns[2]
	if v, _, err := sqlDataBind("mysql", text, nil, 1); err != nil || v != nil {
		t.Fatalf("NULL=%#v %v", v, err)
	}
	if v, _, err := sqlDataBind("mysql", text, sqlString(""), 1); err != nil || v != "" {
		t.Fatalf("empty=%#v %v", v, err)
	}
	text.Nullable = false
	if _, _, err := sqlDataBind("mysql", text, nil, 1); err == nil {
		t.Fatal("NOT NULL accepted SQL NULL")
	}
	oracle := sqlDataTestSchema("oracle")
	for _, value := range []string{"9007199254740993", "12345678901234567890123456789012345678", "00123.4500", "+.00012", "-9.1E+125"} {
		v, bind, err := sqlDataBind("oracle", oracle.Columns[0], &value, 2)
		if err != nil {
			t.Fatalf("Oracle number %s: %v", value, err)
		}
		number, ok := v.(*goora.Number)
		if !ok || bind != ":2" {
			t.Fatalf("Oracle number binding type: %T %s", v, bind)
		}
		actual, err := number.String()
		if err != nil {
			t.Fatal(err)
		}
		wantRat, ok1 := new(big.Rat).SetString(value)
		gotRat, ok2 := new(big.Rat).SetString(actual)
		if !ok1 || !ok2 || wantRat.Cmp(gotRat) != 0 {
			t.Fatalf("Oracle number changed: %s -> %s", value, actual)
		}
	}
	// go-ora binds Number's encoded bytes directly, not Number.String(). Its
	// String() helper treats the boundary exponent byte as zero; production reads
	// use Oracle TO_CHAR and never rely on that helper. Check our normalization
	// independently, including the minimum exponent, without converting to float.
	for _, value := range []string{"1e-130", "-1e-130", "000.00100", "1.234e20"} {
		normalized, _, _, _, err := sqlNormalizeNumber(value)
		want, ok1 := new(big.Rat).SetString(value)
		got, ok2 := new(big.Rat).SetString(normalized)
		if err != nil || !ok1 || !ok2 || want.Cmp(got) != 0 {
			t.Fatalf("numeric normalization lost precision: %s -> %s %v", value, normalized, err)
		}
	}
	for _, value := range []string{"1e126", "1e-131", "123456789012345678901234567890123456789", "NaN", ""} {
		if _, _, err := sqlDataBind("oracle", oracle.Columns[0], &value, 1); err == nil {
			t.Fatalf("unsafe Oracle number accepted: %s", value)
		}
	}
	if value, _, err := sqlDataBind("oracle", oracle.Columns[2], sqlString(""), 1); err != nil || value != nil {
		t.Fatalf("Oracle empty string must be NULL: %#v %v", value, err)
	}
	decimal := mysql.Columns[3]
	decimal.DataType = "decimal(5,2)"
	for _, value := range []string{"1.234", "1234.5"} {
		if _, _, err := sqlDataBind("mysql", decimal, &value, 1); err == nil {
			t.Fatalf("silently rounded decimal accepted: %s", value)
		}
	}
}

func TestSQLDataOracle11gPaginationAndDateBinding(t *testing.T) {
	schema := sqlDataTestSchema("oracle")
	schema.Table.Name = `odd"table`
	query, args, err := sqlDataRowsQuery("oracle", schema, proto.DBDataPayload{FilterColumn: "tenant", FilterValue: "quoted'", Offset: 20}, 5)
	if err != nil || !strings.Contains(query, `"odd""table"`) || !strings.Contains(query, "ROWNUM <= :2") || !strings.Contains(query, "> :3") || strings.Contains(query, " OFFSET ") || !reflect.DeepEqual(args, []any{"quoted'", 26, 20}) {
		t.Fatalf("Oracle pagination: %s %#v %v", query, args, err)
	}
	if !strings.Contains(query, "TO_CHAR(\"id\", 'TM9'") {
		t.Fatal("Oracle NUMBER not converted before float decoding")
	}
	date := sqlDataColumn{Name: "created", DataType: "DATE", kind: "oracle_date", Writable: true}
	if value, bind, err := sqlDataBind("oracle", date, sqlString("2026-10-12"), 1); err != nil || value != "2026-10-12 00:00:00" || !strings.HasPrefix(bind, "TO_DATE(:1,") {
		t.Fatalf("DATE binding: %#v %s %v", value, bind, err)
	}
	if _, _, err := sqlDataBind("oracle", date, sqlString("2026-10-12 00:00:00.1"), 1); err == nil {
		t.Fatal("DATE silently discarded fractional seconds")
	}
	stamp := sqlDataColumn{Name: "created", DataType: "TIMESTAMP(9)", kind: "oracle_timestamp", Writable: true}
	if value, bind, err := sqlDataBind("oracle", stamp, sqlString("2026-10-12 12:00:00.123456789"), 1); err != nil || value != "2026-10-12 12:00:00.123456789" || !strings.HasPrefix(bind, "TO_TIMESTAMP(:1,") {
		t.Fatalf("TIMESTAMP binding: %#v %s %v", value, bind, err)
	}
}

func TestSQLDataExpectedConfigAndPasswordRedaction(t *testing.T) {
	m, c, revision := sqlDataTestManager(t, "mysql")
	for _, p := range []proto.DBDataPayload{{Name: c.Name, Op: "rows", Expected: "stale"}, {Name: c.Name, Op: "insert"}, {Name: c.Name, Op: "unknown", Expected: revision}} {
		if _, err := m.SQLData(p); err == nil {
			t.Fatal("invalid revision/operation reached SQL")
		}
	}
	c.Password = "p@ss:/? word"
	for _, secret := range []string{c.Password, url.QueryEscape(c.Password), url.PathEscape(c.Password), strings.TrimPrefix(url.UserPassword("", c.Password).String(), ":")} {
		err := redactSQLDataError(c, fmt.Errorf("connection failure with %s", secret))
		if strings.Contains(err.Error(), secret) {
			t.Fatal("SQL error exposed connection password")
		}
	}
}

func TestMariaDBAndMultiConditionFiltersAcrossSevenDialects(t *testing.T) {
	// 1. MariaDB requires DBName and enforces STRICT_ALL_TABLES + InnoDB + backticks + op=count.
	noDBMgr := NewDBManager(t.TempDir())
	if err := noDBMgr.Set(proto.DBConn{Name: "maria-nodb", Type: "mariadb", Host: "127.0.0.1", Port: 3306}); err != nil {
		t.Fatal(err)
	}
	if _, err := noDBMgr.Data(proto.DBDataPayload{Name: "maria-nodb", Op: "tables"}); err == nil || !strings.Contains(err.Error(), "MariaDB") {
		t.Fatalf("MariaDB without DBName error = %v", err)
	}

	m, c, rev := sqlDataTestManager(t, "mariadb")
	mariaSchema := sqlDataTestSchema("mariadb")
	row := []driver.Value{"42", "tenantA", "hello", "100"}
	steps := append(sqlDataMetadataSteps("mariadb", mariaSchema),
		sqlDataTestStep{kind: "query", contains: "SELECT COUNT(*) FROM `items` WHERE `id`>=? AND `note` IS NOT NULL", args: []any{"10"}, columns: []string{"c"}, rows: [][]driver.Value{{int64(7)}}},
	)
	steps = append(steps, sqlDataMetadataSteps("mariadb", mariaSchema)...)
	steps = append(steps, sqlDataRowStep("mariadb", row))
	steps = append(steps, sqlDataWritePrefix("mariadb")...)
	steps = append(steps, sqlDataMetadataSteps("mariadb", mariaSchema)...)
	locked := sqlDataRowStep("mariadb", row)
	locked.contains = "WHERE `tenant`=? AND `id`=? FOR UPDATE"
	locked.args = []any{"tenantA", "42"}
	steps = append(steps, locked,
		sqlDataTestStep{kind: "exec", contains: "UPDATE `items` SET `note`=? WHERE `tenant`=? AND `id`=?", args: []any{"updated", "tenantA", "42"}, affected: 1},
		sqlDataTestStep{kind: "commit"},
	)
	conn, _ := sqlDataTestOpen(t, steps...)

	cntOut, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{
		Op:      "count",
		Table:   "items",
		Filters: []proto.DBDataFilter{{Column: "id", Op: "gte", Value: "10"}, {Column: "note", Op: "not_null"}},
	})
	if err != nil || cntOut["total"] != int64(7) || cntOut["expected"] != rev {
		t.Fatalf("MariaDB count = %#v, %v", cntOut, err)
	}
	readOut, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "rows", Table: "items"})
	if err != nil {
		t.Fatal(err)
	}
	tok := readOut["rows"].([]sqlDataRow)[0].RowToken
	updOut, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{
		Op: "update", Table: "items", RowToken: tok, Values: map[string]*string{"note": sqlString("updated")},
	})
	if err != nil || updOut["affected"] != int64(1) {
		t.Fatalf("MariaDB update = %#v, %v", updOut, err)
	}

	// 2. Placeholder sequence across all 7 SQL dialects with unbound IS NULL between bound filters.
	filters := []proto.DBDataFilter{
		{Column: "amount", Op: "gt", Value: "10"},
		{Column: "note", Op: "is_null"},
		{Column: "tenant", Op: "starts_with", Value: "pre_"},
		{Column: "tenant", Op: "ends_with", Value: "%suf"},
		{Column: "amount", Op: "lte", Value: "999"},
	}
	for _, dialect := range []string{"mysql", "mariadb", "postgresql", "oracle", "sqlserver", "dm", "sqlite"} {
		schema := sqlDataTestSchema(dialect)
		if dialect == "sqlite" {
			schema.Columns[0].DataType = "INTEGER"
			schema.Columns[0].baseType = "bigint"
		}
		countSQL, countArgs, err := sqlDataCountQuery(dialect, schema, proto.DBDataPayload{Filters: filters})
		if err != nil {
			t.Fatalf("%s count query failed: %v", dialect, err)
		}
		rowsSQL, rowsArgs, err := sqlDataRowsQuery(dialect, schema, proto.DBDataPayload{Filters: filters, Offset: 15}, 10)
		if err != nil {
			t.Fatalf("%s rows query failed: %v", dialect, err)
		}
		if len(countArgs) != 4 {
			t.Fatalf("%s expected 4 bound filter args, got %d: %#v", dialect, len(countArgs), countArgs)
		}
		switch dialect {
		case "postgresql":
			for _, want := range []string{`"amount">$1`, `"note" IS NULL`, `"tenant" LIKE $2 ESCAPE '!'`, `"tenant" LIKE $3 ESCAPE '!'`, `"amount"<=$4`} {
				if !strings.Contains(countSQL, want) || !strings.Contains(rowsSQL, want) {
					t.Fatalf("postgresql missing %s in %s / %s", want, countSQL, rowsSQL)
				}
			}
		case "sqlserver":
			for _, want := range []string{`[amount]>CONVERT(decimal(30,0), @p1)`, `[note] IS NULL`, `[tenant] LIKE @p2 ESCAPE '!'`, `[tenant] LIKE @p3 ESCAPE '!'`, `[amount]<=CONVERT(decimal(30,0), @p4)`} {
				if !strings.Contains(countSQL, want) || !strings.Contains(rowsSQL, want) {
					t.Fatalf("sqlserver missing %s in %s / %s", want, countSQL, rowsSQL)
				}
			}
		case "oracle":
			for _, want := range []string{`"amount">:1`, `"note" IS NULL`, `"tenant" LIKE :2 ESCAPE '!'`, `"tenant" LIKE :3 ESCAPE '!'`, `"amount"<=:4`} {
				if !strings.Contains(countSQL, want) || !strings.Contains(rowsSQL, want) {
					t.Fatalf("oracle missing %s in %s / %s", want, countSQL, rowsSQL)
				}
			}
			if !strings.Contains(rowsSQL, "ROWNUM <= :5") || !strings.Contains(rowsSQL, "> :6") || len(rowsArgs) != 6 {
				t.Fatalf("oracle pagination placeholders did not follow filter args: %s args=%d", rowsSQL, len(rowsArgs))
			}
		default:
			if strings.Count(countSQL, "?") != 4 {
				t.Fatalf("%s expected 4 '?' placeholders in %s", dialect, countSQL)
			}
		}
	}

	// 3. Reject >8 filters, mixed legacy+V2 filters, boolean/JSON range filters, and injection attempts.
	pgSchema := dialectSchema("postgresql", [2]string{"id", "bigint"}, [2]string{"doc", "json"}, [2]string{"flag", "boolean"})
	for _, bad := range []proto.DBDataPayload{
		{Filters: make([]proto.DBDataFilter, 9)},
		{FilterColumn: "id", FilterValue: "1", Filters: []proto.DBDataFilter{{Column: "id", Op: "eq", Value: "1"}}},
		{Filters: []proto.DBDataFilter{{Column: "flag", Op: "gt", Value: "true"}}},
		{Filters: []proto.DBDataFilter{{Column: "doc", Op: "lte", Value: "{}"}}},
		{Filters: []proto.DBDataFilter{{Column: "id; DROP TABLE t", Op: "eq", Value: "1"}}},
		{Filters: []proto.DBDataFilter{{Column: "id", Op: "eq OR 1=1", Value: "1"}}},
	} {
		if _, _, err := sqlDataWhere("postgresql", pgSchema, bad); err == nil {
			t.Errorf("sqlDataWhere accepted invalid payload: %+v", bad)
		}
	}
	// PostgreSQL JSON ne & starts_with
	whereSQL, whereArgs, err := sqlDataWhere("postgresql", pgSchema, proto.DBDataPayload{
		Filters: []proto.DBDataFilter{
			{Column: "doc", Op: "ne", Value: `{"a":1}`},
			{Column: "doc", Op: "starts_with", Value: `{"a"`},
		},
	})
	if err != nil || whereSQL != ` WHERE CAST("doc" AS jsonb)<>CAST($1 AS jsonb) AND CAST("doc" AS text) LIKE $2 ESCAPE '!'` || !reflect.DeepEqual(whereArgs, []any{`{"a":1}`, `{"a"%`}) {
		t.Fatalf("postgresql json ne/starts_with: %s %#v %v", whereSQL, whereArgs, err)
	}
}
