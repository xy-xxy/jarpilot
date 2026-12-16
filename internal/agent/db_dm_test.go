package agent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestDamengConnectionConfiguration(t *testing.T) {
	c := proto.DBConn{Name: "dm-main", Type: "dm", Host: "127.0.0.1", Port: 5236, User: "APP", Password: "p@ss:/?#", DBName: "BUSINESS"}
	if runtime.GOARCH == "386" {
		u, err := url.Parse(dmDSN(c))
		if err != nil || u.Scheme != "dm" || u.Host != "127.0.0.1:5236" || u.User.Username() != c.User || u.Query().Get("schema") != c.DBName || u.Query().Get("connectTimeout") != "8000" {
			t.Fatalf("Dameng DSN metadata: %v %v", u, err)
		}
		password, ok := u.User.Password()
		if !ok || password != c.Password || strings.Contains(dmDSN(c), c.Password) {
			t.Fatal("32-bit Dameng DSN did not escape credentials")
		}
	} else if got := dmDSN(c); !strings.Contains(got, "dm://APP:"+c.Password+"@127.0.0.1:5236?") || !strings.Contains(got, "&schema=BUSINESS") {
		t.Fatalf("Dameng mirror requires raw userinfo and schema: %q", got)
	}
	if err := validateDMConn(proto.DBConn{User: "BAD:USER"}); err == nil {
		t.Fatal("ambiguous Dameng username was accepted")
	}
	if err := validateDMConn(proto.DBConn{DBName: "SCHEMA&OTHER"}); err == nil {
		t.Fatal("ambiguous Dameng schema was accepted")
	}
	if redacted := redactSQLDataError(c, fmt.Errorf("dial failed: %s", dmDSN(c))).Error(); strings.Contains(redacted, c.Password) || strings.Contains(redacted, url.QueryEscape(c.Password)) {
		t.Fatal("Dameng connection error exposed the password")
	}
	drivers := sql.Drivers()
	found := false
	for _, name := range drivers {
		if name == "dm" {
			found = true
		}
	}
	if !found {
		t.Fatal("Dameng driver was not registered")
	}
	db, err := sqlOpen(c)
	if err != nil {
		t.Fatalf("Dameng connection could not be constructed: %v", err)
	}
	_ = db.Close()
	m := NewDBManager(t.TempDir())
	if err := m.Set(c); err != nil {
		t.Fatal(err)
	}
	list := m.List()
	if len(list) != 1 || list[0].Type != "dm" || list[0].DBName != "BUSINESS" || list[0].Password != "" {
		t.Fatalf("Dameng connection was not stored safely: %+v", list)
	}
	if !sqlDataSupported("dm") || sqlPlaceholder("dm", 1) != "?" || sqlIdentifier("dm", `A"B`) != `"A""B"` {
		t.Fatal("Dameng SQLData dialect metadata mismatch")
	}
}

func TestDamengSQLDataSchemaQueriesTypesAndMutations(t *testing.T) {
	for _, q := range []string{sqlCatalogQuery("dm", false), sqlCatalogQuery("dm", true), sqlColumnsQuery("dm"), sqlPrimaryKeyQuery("dm"), dmIdentityColumnsQuery} {
		if !strings.Contains(q, "SYS_CONTEXT('USERENV','CURRENT_SCHEMA')") || strings.Contains(q, "USER_OBJECTS") || strings.Contains(q, "USER_TAB_COLS") || strings.Contains(q, "USER_CONSTRAINTS") {
			t.Fatalf("Dameng metadata query did not scope to CURRENT_SCHEMA via ALL_* views: %s", q)
		}
	}
	for dataType, want := range map[string]string{
		"BYTE":                     "integer",
		"TINYINT":                  "integer",
		"SMALLINT":                 "integer",
		"INT":                      "integer",
		"INTEGER":                  "integer",
		"BIGINT":                   "integer",
		"NUMBER":                   "number",
		"DECIMAL":                  "number",
		"NUMERIC":                  "number",
		"DEC":                      "number",
		"FLOAT":                    "number",
		"DOUBLE":                   "number",
		"DOUBLE PRECISION":         "number",
		"REAL":                     "number",
		"BIT":                      "boolean",
		"CHAR":                     "text",
		"CHARACTER":                "text",
		"VARCHAR":                  "text",
		"VARCHAR2":                 "text",
		"NCHAR":                    "text",
		"NVARCHAR":                 "text",
		"NVARCHAR2":                "text",
		"DATE":                     "date",
		"TIME":                     "time",
		"DATETIME":                 "datetime",
		"TIMESTAMP":                "datetime",
		"TIMESTAMP(6)":             "datetime",
		"TEXT":                     "unsupported",
		"CLOB":                     "unsupported",
		"LONGVARCHAR":              "unsupported",
		"BLOB":                     "unsupported",
		"TIMESTAMP WITH TIME ZONE": "unsupported",
	} {
		if got := sqlColumnKind("dm", dataType); got != want {
			t.Errorf("sqlColumnKind(dm, %q) = %q, want %q", dataType, got, want)
		}
	}
	byteCol := sqlDataColumn{Name: "FLAG", DataType: "BYTE", baseType: "byte", kind: "integer", Writable: true}
	if val, bind, err := sqlDataBind("dm", byteCol, sqlString("127"), 1); err != nil || val != "127" || bind != "?" {
		t.Fatalf("Dameng BYTE valid bind: %v %s %v", val, bind, err)
	}
	if _, _, err := sqlDataBind("dm", byteCol, sqlString("128"), 1); err == nil {
		t.Fatal("Dameng BYTE accepted out-of-range 128")
	}
	textCol := sqlDataColumn{Name: "NAME", DataType: "VARCHAR(32)", baseType: "varchar", kind: "text", Nullable: false, Writable: true, maxChars: 32}
	if val, bind, err := sqlDataBind("dm", textCol, sqlString(""), 1); err != nil || val != "" || bind != "?" {
		t.Fatalf("Dameng empty string must stay distinct from NULL: val=%#v bind=%s err=%v", val, bind, err)
	}

	m, c, rev := sqlDataTestManager(t, "dm")
	dmMetaSteps := func(tempFlag string, identityErr error) []sqlDataTestStep {
		return []sqlDataTestStep{
			{kind: "query", contains: "ALL_OBJECTS", args: []any{"ORDERS"}, columns: []string{"name", "type", "temp"}, rows: [][]driver.Value{{"ORDERS", "TABLE", tempFlag}}},
			{kind: "query", contains: "ALL_TAB_COLS", args: []any{"ORDERS"}, columns: []string{"name", "type", "display", "nullable", "default", "extra", "len"}, rows: [][]driver.Value{
				{"ID", "BIGINT", "BIGINT", "N", nil, "", nil},
				{"TITLE", "VARCHAR", "VARCHAR(64)", "N", nil, "", int64(64)},
				{"CREATED_AT", "TIMESTAMP", "TIMESTAMP", "Y", nil, "", nil},
				{"BODY", "CLOB", "CLOB", "Y", nil, "", nil},
			}},
			{kind: "query", contains: "SYS.SYSCOLUMNS", args: []any{"ORDERS"}, columns: []string{"name"}, rows: [][]driver.Value{{"ID"}}, err: identityErr},
			{kind: "query", contains: "ALL_CONSTRAINTS", args: []any{"ORDERS"}, columns: []string{"col"}, rows: [][]driver.Value{{"ID"}}},
		}
	}

	// Schema with IDENTITY column and CLOB column; also verify fault-tolerance if SYS.SYSCOLUMNS errors.
	steps := append([]sqlDataTestStep{}, dmMetaSteps("N", nil)...)
	steps = append(steps, dmMetaSteps("N", errors.New("insufficient privilege on SYS.SYSCOLUMNS"))...)
	// Temporary table -> read-only
	steps = append(steps, dmMetaSteps("Y", nil)...)
	// Count query
	steps = append(steps, dmMetaSteps("N", nil)...)
	steps = append(steps, sqlDataTestStep{
		kind:     "query",
		contains: `SELECT COUNT(*) FROM "ORDERS" WHERE "ID">=? AND "TITLE" LIKE ? ESCAPE '!'`,
		args:     []any{"10", "ORD!_%"},
		columns:  []string{"count"},
		rows:     [][]driver.Value{{int64(42)}},
	})
	conn, _ := sqlDataTestOpen(t, steps...)

	schemaOut, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "schema", Table: "ORDERS"})
	if err != nil {
		t.Fatalf("Dameng schema failed: %v", err)
	}
	cols := schemaOut["columns"].([]sqlDataColumn)
	if !cols[0].PrimaryKey || !cols[0].Generated || !cols[0].HasDefault || cols[0].Writable {
		t.Fatalf("Dameng IDENTITY column was not marked generated/non-writable: %+v", cols[0])
	}
	if cols[3].Writable || cols[3].kind != "unsupported" {
		t.Fatalf("Dameng CLOB column must stay unsupported/non-writable: %+v", cols[3])
	}

	if _, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "schema", Table: "ORDERS"}); err != nil {
		t.Fatalf("Dameng schema failed when SYS.SYSCOLUMNS errored: %v", err)
	}

	tempOut, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{Op: "schema", Table: "ORDERS"})
	if err != nil || tempOut["read_only_reason"] != "临时表仅支持浏览" {
		t.Fatalf("Dameng temporary table read-only check failed: %#v %v", tempOut, err)
	}

	countOut, err := m.sqlDataOnConnection(context.Background(), conn, c, rev, proto.DBDataPayload{
		Op:    "count",
		Table: "ORDERS",
		Filters: []proto.DBDataFilter{
			{Column: "ID", Op: "gte", Value: "10"},
			{Column: "TITLE", Op: "starts_with", Value: "ORD_"},
		},
	})
	if err != nil || countOut["total"] != int64(42) || countOut["table"] != "ORDERS" {
		t.Fatalf("Dameng count failed: %#v %v", countOut, err)
	}

	dmSchema := sqlDataSchema{
		Table:      sqlDataTable{Name: "ORDERS", Type: "TABLE", engine: "N"},
		PrimaryKey: []string{"ID"},
		Columns:    cols[:3], // without CLOB so rows are editable
	}
	rowsSQL, rowsArgs, err := sqlDataRowsQuery("dm", dmSchema, proto.DBDataPayload{
		Offset:  20,
		Filters: []proto.DBDataFilter{{Column: "TITLE", Op: "ne", Value: ""}},
	}, 10)
	if err != nil {
		t.Fatalf("Dameng rows query error: %v", err)
	}
	if !strings.Contains(rowsSQL, `RTRIM(RTRIM(TO_CHAR("CREATED_AT", 'YYYY-MM-DD HH24:MI:SS.FF6'), '0'), '.')`) ||
		!strings.Contains(rowsSQL, `CAST("ID" AS VARCHAR(128))`) ||
		!strings.Contains(rowsSQL, `WHERE "TITLE"<>? ORDER BY "ID" ASC LIMIT 11 OFFSET 20`) ||
		!reflect.DeepEqual(rowsArgs, []any{""}) {
		t.Fatalf("Dameng rows SQL mismatch: %s args=%#v", rowsSQL, rowsArgs)
	}
}
