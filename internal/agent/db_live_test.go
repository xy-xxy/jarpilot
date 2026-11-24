package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// TestLiveDatabases runs against real servers when JARPILOT_LIVE_DB holds a
// JSON array of connections. It creates and drops the table jp_live.
func TestLiveDatabases(t *testing.T) {
	raw := os.Getenv("JARPILOT_LIVE_DB")
	if raw == "" {
		t.Skip("JARPILOT_LIVE_DB is not set")
	}
	var conns []proto.DBConn
	if err := json.Unmarshal([]byte(raw), &conns); err != nil {
		t.Fatal(err)
	}
	ddl := map[string]string{
		"mysql":      "CREATE TABLE jp_live (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(20) NOT NULL, price DECIMAL(10,2), at DATETIME(6), doc JSON)",
		"postgresql": "CREATE TABLE jp_live (id serial PRIMARY KEY, name varchar(20) NOT NULL, price numeric(10,2), at timestamp, doc json, docb jsonb, ok boolean, uid uuid, d date, tm time, f double precision, raw bytea, tz timestamptz)",
		"oracle":     "CREATE TABLE jp_live (id NUMBER PRIMARY KEY, name VARCHAR2(20) NOT NULL, price NUMBER(10,2), at TIMESTAMP)",
		"sqlserver":  "CREATE TABLE jp_live (id INT IDENTITY PRIMARY KEY, name NVARCHAR(20) NOT NULL, price DECIMAL(10,2), at DATETIME2(7), old DATETIME, small SMALLDATETIME, ok BIT, uid UNIQUEIDENTIFIER, d DATE, tm TIME(7), f FLOAT, cash MONEY, code VARCHAR(20) COLLATE Latin1_General_CI_AS, han VARCHAR(20) COLLATE Chinese_PRC_CI_AS, raw VARBINARY(8), rv ROWVERSION, total AS price * 2)",
	}
	insert := map[string]map[string]string{
		"mysql":      {"name": "甲'乙", "price": "12.30", "at": "2026-01-02 03:04:05.123456", "doc": `{"a": [1]}`},
		"postgresql": {"name": "甲'乙", "price": "12.30", "at": "2026-01-02 03:04:05.123456", "doc": `{"a":[1]}`, "docb": `{"b": 2}`, "ok": "t", "uid": "00112233-4455-6677-8899-aabbccddeeff", "d": "2026-02-28", "tm": "23:59:58.5", "f": "0.1"},
		"oracle":     {"id": "1", "name": "甲'乙", "price": "12.3", "at": "2026-01-02 03:04:05.123456789"},
		"sqlserver":  {"name": "甲'乙[%_", "price": "12.30", "at": "2026-01-02 03:04:05.1234567", "old": "2026-01-02 03:04:05.123", "small": "2026-01-02 03:04:00", "ok": "true", "uid": "00112233-4455-6677-8899-AABBCCDDEEFF", "d": "2026-02-28", "tm": "23:59:58.1234567", "f": "0.1", "cash": "9.9999", "code": "abc", "han": "中文"},
	}
	for _, conn := range conns {
		conn := conn
		t.Run(conn.Name, func(t *testing.T) {
			m := NewDBManager(t.TempDir())
			if err := m.Set(conn); err != nil {
				t.Fatal(err)
			}
			ping, err := m.Ping(conn.Name)
			if err != nil || ping["ok"] != true || ping["version"] == "" {
				t.Fatalf("ping: %v %v", ping, err)
			}
			t.Logf("version %v", ping["version"])
			wrong := conn
			wrong.Name, wrong.Password = "wrong", "Wrong-pass'1\\"
			if err := m.Set(wrong); err != nil {
				t.Fatal(err)
			}
			if ping, err := m.Ping("wrong"); err != nil || ping["ok"] != false || strings.Contains(fmt.Sprint(ping["error"]), wrong.Password) {
				t.Errorf("wrong password: %v %v", ping, err)
			} else {
				t.Logf("wrong password: %v", ping["error"])
			}
			query := func(sql string) map[string]any {
				t.Helper()
				out, err := m.Query(conn.Name, sql)
				if err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
				return out
			}
			_, _ = m.Query(conn.Name, "DROP TABLE jp_live")
			query(ddl[conn.Type])
			defer m.Query(conn.Name, "DROP TABLE jp_live")
			data := func(p proto.DBDataPayload) (map[string]any, error) {
				p.Name = conn.Name
				return m.Data(p)
			}
			table := "jp_live"
			if conn.Type == "oracle" {
				table = "JP_LIVE"
			}
			col := func(name string) string {
				if conn.Type == "oracle" {
					return strings.ToUpper(name)
				}
				return name
			}
			tables, err := data(proto.DBDataPayload{Op: "tables"})
			if err != nil || !strings.Contains(fmt.Sprint(tables["tables"]), table) {
				t.Fatalf("tables: %v %v", tables, err)
			}
			expected := tables["expected"].(string)
			schema, err := data(proto.DBDataPayload{Op: "schema", Table: table})
			if err != nil || fmt.Sprint(schema["primary_key"]) != "["+col("id")+"]" || schema["read_only_reason"] != "" {
				t.Fatalf("schema: %+v %v", schema, err)
			}
			for _, c := range schema["columns"].([]sqlDataColumn) {
				t.Logf("  %s %s kind=%s writable=%v generated=%v default=%v max=%d", c.Name, c.DataType, c.kind, c.Writable, c.Generated, c.HasDefault, c.maxChars)
			}
			values := map[string]*string{}
			for name, value := range insert[conn.Type] {
				values[col(name)] = text(value)
			}
			if out, err := data(proto.DBDataPayload{Op: "insert", Table: table, Expected: expected, Values: values}); err != nil || out["affected"] != int64(1) {
				t.Fatalf("insert: %v %v", out, err)
			}
			rows := func(p proto.DBDataPayload) []sqlDataRow {
				t.Helper()
				p.Op, p.Table = "rows", table
				out, err := data(p)
				if err != nil {
					t.Fatalf("rows %+v: %v", p, err)
				}
				return out["rows"].([]sqlDataRow)
			}
			got := rows(proto.DBDataPayload{})
			if len(got) != 1 {
				t.Fatalf("rows: %+v", got)
			}
			for name, value := range got[0].Values {
				if value == nil {
					t.Logf("  %s = NULL", name)
				} else {
					t.Logf("  %s = %s", name, *value)
				}
			}
			// Filtering by the displayed value must find the row again.
			for name, value := range got[0].Values {
				if value == nil || strings.HasPrefix(*value, "[不支持") {
					continue
				}
				if conn.Type == "mysql" && name == "doc" || conn.Type == "oracle" && name == "AT" {
					continue // JSON equality and fractional timestamps are not comparable as text
				}
				if found := rows(proto.DBDataPayload{FilterColumn: name, FilterValue: *value}); len(found) != 1 {
					t.Errorf("filter %s=%s found %d rows", name, *value, len(found))
				}
				if found := rows(proto.DBDataPayload{SortColumn: name, SortDesc: true}); len(found) != 1 {
					t.Errorf("sort by %s found %d rows", name, len(found))
				}
			}
			if found := rows(proto.DBDataPayload{FilterColumn: col("name"), FilterOp: "contains", FilterValue: "'"}); len(found) != 1 {
				t.Errorf("contains found %d rows", len(found))
			}
			if found := rows(proto.DBDataPayload{FilterColumn: col("name"), FilterOp: "contains", FilterValue: "[x"}); len(found) != 0 {
				t.Errorf("wildcards were not escaped: %d rows", len(found))
			}
			if found := rows(proto.DBDataPayload{FilterColumn: col("at"), FilterOp: "is_null"}); len(found) != 0 {
				t.Errorf("is_null found %d rows", len(found))
			}
			current := func() sqlDataRow { return rows(proto.DBDataPayload{})[0] }
			hasToken := current().RowToken != ""
			if wantToken := conn.Type != "postgresql" && conn.Type != "sqlserver"; hasToken != wantToken {
				t.Errorf("row with unsupported column types: token=%v", hasToken)
			}
			// Drop the types that make rows read-only, then edit.
			switch conn.Type {
			case "postgresql":
				query("ALTER TABLE jp_live DROP COLUMN raw, DROP COLUMN tz")
			case "sqlserver":
				query("ALTER TABLE jp_live DROP COLUMN raw, rv")
			}
			stale := current()
			if stale.RowToken == "" {
				t.Fatalf("row is not editable: %s", stale.ReadOnlyReason)
			}
			query("UPDATE jp_live SET price=99")
			if _, err := data(proto.DBDataPayload{Op: "update", Table: table, Expected: expected, RowToken: stale.RowToken, Values: map[string]*string{col("price"): text("1")}}); err == nil || !strings.Contains(err.Error(), "已被其他操作修改") {
				t.Errorf("concurrent change was overwritten: %v", err)
			}
			if out, err := data(proto.DBDataPayload{Op: "update", Table: table, Expected: expected, RowToken: current().RowToken, Values: map[string]*string{col("price"): text("7.25"), col("name"): text("丙")}}); err != nil || out["affected"] != int64(1) {
				t.Fatalf("update: %v %v", out, err)
			}
			if row := current(); *row.Values[col("name")] != "丙" || *row.Values[col("price")] != "7.25" {
				t.Errorf("updated row: %v %v", *row.Values[col("name")], *row.Values[col("price")])
			}
			if conn.Type != "oracle" { // whose NUMBER columns are listed without their scale
				if _, err := data(proto.DBDataPayload{Op: "update", Table: table, Expected: expected, RowToken: current().RowToken, Values: map[string]*string{col("price"): text("1.239")}}); err == nil {
					t.Error("a value that would be rounded was accepted")
				}
			}
			if conn.Type == "sqlserver" {
				if _, err := data(proto.DBDataPayload{Op: "update", Table: table, Expected: expected, RowToken: current().RowToken, Values: map[string]*string{"code": text("中文")}}); err == nil || !strings.Contains(err.Error(), "存不下") {
					t.Errorf("characters were silently lost: %v", err)
				}
				if _, err := data(proto.DBDataPayload{Op: "update", Table: table, Expected: expected, RowToken: current().RowToken, Values: map[string]*string{"code": text("é"), "han": text("汉字")}}); err != nil {
					t.Errorf("storable characters refused: %v", err)
				}
				if out := query("EXEC sp_help 'jp_live'"); len(out["columns"].([]string)) == 0 {
					t.Errorf("EXEC returned no rows: %v", out)
				}
				if out := query("SELECT uid FROM jp_live"); out["rows"].([][]string)[0][0] != "00112233-4455-6677-8899-AABBCCDDEEFF" {
					t.Errorf("GUID in console: %v", out["rows"])
				}
				if _, err := m.Query(conn.Name, "EXEC sp_executesql N'SELECT 1; RAISERROR(''late'', 16, 1)'"); err == nil || !strings.Contains(err.Error(), "late") {
					t.Errorf("error after the first result set was lost: %v", err)
				}
			}
			if conn.Type == "postgresql" {
				if out := query("SELECT 'C:\\' AS p, doc->>'a' FROM jp_live WHERE docb @> '{\"b\":2}'"); out["rows"].([][]string)[0][0] != `C:\` {
					t.Errorf("console: %v", out["rows"])
				}
			}
			// Batches are one transaction.
			if _, err := m.QueryBatchExpected(conn.Name, "UPDATE jp_live SET price=1; UPDATE jp_missing SET price=2", ""); err == nil || !strings.Contains(err.Error(), "已回滚") {
				t.Errorf("failing batch: %v", err)
			}
			if row := current(); *row.Values[col("price")] != "7.25" {
				t.Errorf("batch was not rolled back: %s", *row.Values[col("price")])
			}
			if out, err := m.QueryBatchExpected(conn.Name, "UPDATE jp_live SET price=1; SELECT price FROM jp_live", ""); err != nil || len(out["results"].([]map[string]any)) != 2 {
				t.Errorf("batch: %v %v", out, err)
			}
			// Paging
			for i := 2; i <= 5; i++ {
				if conn.Type == "oracle" {
					query(fmt.Sprintf("INSERT INTO jp_live (id, name) VALUES (%d, 'n%d')", i, i))
				} else {
					query(fmt.Sprintf("INSERT INTO jp_live (name) VALUES ('n%d')", i))
				}
			}
			out, err := data(proto.DBDataPayload{Op: "rows", Table: table, Limit: 2, Offset: 2})
			if err != nil || len(out["rows"].([]sqlDataRow)) != 2 || out["has_more"] != true || *out["rows"].([]sqlDataRow)[0].Values[col("id")] != "3" {
				t.Errorf("page: %+v %v", out, err)
			}
			if out, err := data(proto.DBDataPayload{Op: "rows", Table: table, Limit: 2, Offset: 4}); err != nil || len(out["rows"].([]sqlDataRow)) != 1 || out["has_more"] != false {
				t.Errorf("last page: %+v %v", out, err)
			}
			if out, err := data(proto.DBDataPayload{Op: "delete", Table: table, Expected: expected, RowToken: rows(proto.DBDataPayload{})[0].RowToken}); err != nil || out["affected"] != int64(1) {
				t.Errorf("delete: %v %v", out, err)
			}
			if left := rows(proto.DBDataPayload{}); len(left) != 4 {
				t.Errorf("rows left: %d", len(left))
			}
		})
	}
}
