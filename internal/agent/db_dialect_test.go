package agent

import (
	"reflect"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func TestSplitSQLStatementsPerDialect(t *testing.T) {
	for _, tc := range []struct {
		dialect, script string
		want            []string
	}{
		{"mysql", `SELECT 'a\';b'; SELECT 2 # x;y`, []string{`SELECT 'a\';b'`, `SELECT 2 # x;y`}},
		{"mysql", "SELECT 5--1; SELECT `a;b`", []string{"SELECT 5--1", "SELECT `a;b`"}},
		{"mariadb", `SELECT 'a\';b'; SELECT 2 # x;y`, []string{`SELECT 'a\';b'`, `SELECT 2 # x;y`}},
		{"mariadb", "SELECT 5--1; SELECT `a;b`", []string{"SELECT 5--1", "SELECT `a;b`"}},
		{"sqlite", `SELECT 'C:\'; SELECT "a;b" FROM t`, []string{`SELECT 'C:\'`, `SELECT "a;b" FROM t`}},
		// A backslash is an ordinary character in standard strings.
		{"postgresql", `SELECT 'C:\'; SELECT 2`, []string{`SELECT 'C:\'`, `SELECT 2`}},
		{"postgresql", `SELECT E'a\';b'; SELECT 2`, []string{`SELECT E'a\';b'`, `SELECT 2`}},
		{"postgresql", `SELECT j #> '{a;b}' FROM t; SELECT 2`, []string{`SELECT j #> '{a;b}' FROM t`, `SELECT 2`}},
		{"postgresql", `DO $x$ a; $$ b; $x$; SELECT $1 + 2; SELECT a$b$c`, []string{`DO $x$ a; $$ b; $x$`, `SELECT $1 + 2`, `SELECT a$b$c`}},
		{"postgresql", `SELECT 1 /* a /* ; */ ; */; SELECT 2--;`, []string{`SELECT 1 /* a /* ; */ ; */`, `SELECT 2--;`}},
		{"sqlserver", `SELECT [a;]]b] FROM #tmp; SELECT 'C:\'`, []string{`SELECT [a;]]b] FROM #tmp`, `SELECT 'C:\'`}},
		{"oracle", `SELECT 'C:\' FROM dual; SELECT "a;b" FROM t`, []string{`SELECT 'C:\' FROM dual`, `SELECT "a;b" FROM t`}},
	} {
		got, err := splitSQLStatements(tc.dialect, tc.script)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s %q = %q, %v", tc.dialect, tc.script, got, err)
		}
	}
	for _, tc := range [][2]string{{"postgresql", "SELECT $$a"}, {"postgresql", "/* a /* b */"}, {"sqlserver", "SELECT [a"}, {"mysql", "SELECT 'a"}} {
		if _, err := splitSQLStatements(tc[0], tc[1]); err == nil {
			t.Errorf("%s accepted unterminated %q", tc[0], tc[1])
		}
	}
}

func TestDatabaseTypes(t *testing.T) {
	wantTypes := []string{"redis", "mysql", "mariadb", "postgresql", "oracle", "sqlserver", "dm", "sqlite", "mongodb", "cache"}
	if !reflect.DeepEqual(dbTypes, wantTypes) {
		t.Fatalf("dbTypes = %v, want %v", dbTypes, wantTypes)
	}
	nonSQL := map[string]bool{"redis": true, "mongodb": true, "cache": true}
	for _, kind := range wantTypes {
		wantSQL := !nonSQL[kind]
		if !validDBType(kind) || isSQLType(kind) != wantSQL || sqlDataSupported(kind) != wantSQL {
			t.Errorf("%s is not classified correctly: valid=%v sql=%v data=%v", kind, validDBType(kind), isSQLType(kind), sqlDataSupported(kind))
		}
	}
	for _, unknown := range []string{"", "cassandra", "clickhouse", "unknown"} {
		if validDBType(unknown) || isSQLType(unknown) || sqlDataSupported(unknown) {
			t.Errorf("unknown type %q accepted", unknown)
		}
	}
	for kind, label := range map[string]string{
		"mysql":      "MySQL",
		"mariadb":    "MariaDB",
		"postgresql": "PostgreSQL",
		"oracle":     "Oracle",
		"sqlserver":  "SQL Server",
		"dm":         "达梦",
		"sqlite":     "SQLite",
		"mongodb":    "MongoDB",
		"cache":      "InterSystems Caché",
	} {
		if got := dbTypeLabel(kind); got != label {
			t.Errorf("dbTypeLabel(%q) = %q, want %q", kind, got, label)
		}
	}
	// Without a user the drivers would log in as the Agent's own account.
	for _, kind := range []string{"postgresql", "sqlserver"} {
		if _, err := sqlOpen(proto.DBConn{Type: kind, Host: "127.0.0.1", Port: 1}); err == nil || !strings.Contains(err.Error(), "用户名") {
			t.Errorf("%s without user: %v", kind, err)
		}
	}
}

func TestPostgresDSNQuoting(t *testing.T) {
	dsn := postgresDSN(proto.DBConn{Host: "h", Port: 5432, User: "u' sslmode=disable", Password: `p\'w`}, "require")
	for _, want := range []string{`user='u\' sslmode=disable' `, `password='p\\\'w' `, `dbname='postgres' `, `sslmode='require' `} {
		if !strings.Contains(dsn, want) {
			t.Errorf("DSN %s lacks %s", dsn, want)
		}
	}
	if !strings.Contains(postgresDSN(proto.DBConn{Host: "h", Port: 1, User: "u"}, "disable"), "password='' ") {
		t.Error("an empty password must be explicit, or ~/.pgpass would be used")
	}
	t.Setenv("PGSERVICE", "x")
	if _, err := newPostgresConnector(proto.DBConn{Type: "postgresql", Host: "h", Port: 1, User: "u"}); err == nil {
		t.Error("driver panic was not turned into an error")
	}
}

func dialectSchema(dialect string, columns ...[2]string) sqlDataSchema {
	schema := sqlDataSchema{Table: sqlDataTable{Name: "t", Type: "BASE TABLE"}, PrimaryKey: []string{"id"}}
	for _, c := range columns {
		base := c[1]
		if i := strings.IndexByte(base, '('); i >= 0 {
			base = base[:i]
		}
		schema.Columns = append(schema.Columns, sqlDataColumn{Name: c[0], DataType: c[1], baseType: base, kind: sqlColumnKind(dialect, base), Nullable: true, Writable: true, PrimaryKey: c[0] == "id"})
	}
	return schema
}

func text(value string) *string { return &value }

func TestPostgresAndSQLServerStatements(t *testing.T) {
	pg := dialectSchema("postgresql", [2]string{"id", "bigint"}, [2]string{"doc", "json"}, [2]string{"on", "boolean"})
	query, args, err := sqlDataRowsQuery("postgresql", pg, proto.DBDataPayload{Offset: 20, FilterColumn: "doc", FilterOp: "contains", FilterValue: "a%", SortColumn: "doc", SortDesc: true}, 10)
	if err != nil || !strings.Contains(query, `WHERE CAST("doc" AS text) LIKE $1 ESCAPE '!' ORDER BY CAST("doc" AS text) DESC, "id" ASC LIMIT 11 OFFSET 20`) || !reflect.DeepEqual(args, []any{"%a!%%"}) {
		t.Fatalf("PostgreSQL page: %s %v %v", query, args, err)
	}
	query, args, err = sqlDataMutationQuery("postgresql", pg, proto.DBDataPayload{Op: "update", Values: map[string]*string{"on": text("T"), "doc": nil}}, map[string]*string{"id": text("7")})
	if err != nil || query != `UPDATE "t" SET "doc"=$1, "on"=$2 WHERE "id"=$3` || !reflect.DeepEqual(args, []any{nil, "true", "7"}) {
		t.Fatalf("PostgreSQL update: %s %v %v", query, args, err)
	}
	ms := dialectSchema("sqlserver", [2]string{"id", "int"}, [2]string{"price", "money"}, [2]string{"at", "datetime2(7)"}, [2]string{"name", "nvarchar(20)"}, [2]string{"small", "tinyint"}, [2]string{"raw", "varbinary(8)"})
	query, args, err = sqlDataRowsQuery("sqlserver", ms, proto.DBDataPayload{Offset: 20, FilterColumn: "name", FilterOp: "contains", FilterValue: "a[b"}, 10)
	if err != nil || !strings.Contains(query, "ROW_NUMBER() OVER (ORDER BY [id] ASC) AS [JP_PAGE_0] FROM [t] WHERE [name] LIKE @p1 ESCAPE '!') jp_page WHERE [JP_PAGE_0] > 20 AND [JP_PAGE_0] <= 31 ORDER BY [JP_PAGE_0]") || !reflect.DeepEqual(args, []any{"%a![b%"}) {
		t.Fatalf("SQL Server page: %s %v %v", query, args, err)
	}
	query, _, err = sqlDataMutationQuery("sqlserver", ms, proto.DBDataPayload{Op: "insert", Values: map[string]*string{"at": text("2026-01-02 03:04:05.1234567"), "price": text("1.5"), "name": text("x")}}, nil)
	if err != nil || query != "INSERT INTO [t] ([at], [name], [price]) VALUES (CONVERT(datetime2(7), @p1, 121), @p2, CONVERT(money, @p3))" {
		t.Fatalf("SQL Server insert: %s %v", query, err)
	}
	if query, _, err = sqlDataMutationQuery("sqlserver", ms, proto.DBDataPayload{Op: "insert"}, nil); err != nil || query != "INSERT INTO [t] DEFAULT VALUES" {
		t.Fatalf("SQL Server empty insert: %s %v", query, err)
	}
	if sqlIdentifier("sqlserver", "a]b") != "[a]]b]" || sqlIdentifier("postgresql", `a"b`) != `"a""b"` {
		t.Error("identifier quoting")
	}
	for _, bad := range []struct {
		column int
		value  string
	}{{4, "256"}, {4, "-1"}, {0, "2147483648"}, {2, "2026-13-01 00:00:00"}, {5, "0x00"}, {1, "1;DROP"}} {
		if _, _, err := sqlDataBind("sqlserver", ms.Columns[bad.column], &bad.value, 1); err == nil {
			t.Errorf("SQL Server accepted %s for %s", bad.value, ms.Columns[bad.column].DataType)
		}
	}
	hostile := ms.Columns[0]
	hostile.DataType = "int); DROP TABLE t--"
	if _, _, err := sqlDataBind("sqlserver", hostile, text("1"), 1); err == nil {
		t.Error("type name was not validated before use in SQL")
	}
	for _, bad := range []string{"yes", "2", ""} {
		if _, _, err := sqlDataBind("postgresql", pg.Columns[2], &bad, 1); err == nil {
			t.Errorf("boolean accepted %q", bad)
		}
	}
}

func TestSQLCellRendering(t *testing.T) {
	// SQL Server stores the first three GUID groups little-endian.
	guid := []byte{0x33, 0x22, 0x11, 0x00, 0x55, 0x44, 0x77, 0x66, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	if got := sqlCell("UNIQUEIDENTIFIER", guid); got != "00112233-4455-6677-8899-AABBCCDDEEFF" {
		t.Errorf("GUID = %s", got)
	}
	if got := sqlCell("", []byte{0xff, 0x00}); got != "0xff00" {
		t.Errorf("binary = %s", got)
	}
	if got := sqlCell("", []byte("文本")); got != "文本" || sqlCell("", nil) != "(null)" {
		t.Errorf("text = %s", got)
	}
	for value, want := range map[string]string{"1.000000000000000e-001": "0.1", "-1.2500000e+002": "-125", "0.000000000000000e+000": "0", "1.000000000000000e-010": "1e-10", "12.30": "12.30", "1e100": "1e100"} {
		if got := plainSQLServerFloat(value); got != want {
			t.Errorf("%s = %s, want %s", value, got, want)
		}
	}
	for _, tc := range []struct {
		dialect, query string
		want           bool
	}{{"sqlserver", "EXEC sp_help", true}, {"mysql", "EXEC x", false}, {"postgresql", "VALUES (1)", true}, {"sqlserver", "UPDATE t SET a=1", false}} {
		if isReadQuery(tc.dialect, tc.query) != tc.want {
			t.Errorf("isReadQuery(%s, %s)", tc.dialect, tc.query)
		}
	}
}
