package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"jarpilot/internal/proto"
)

const (
	sqlDataTimeout     = 20 * time.Second
	sqlDataPageMax     = 100
	sqlDataOffsetMax   = 100000
	sqlDataColumnMax   = 128
	sqlDataCellMax     = 4096
	sqlDataResponseMax = 4 << 20
	sqlDataTableMax    = 1000
)

type sqlDataColumn struct {
	Name       string `json:"name"`
	DataType   string `json:"data_type"`
	Nullable   bool   `json:"nullable"`
	PrimaryKey bool   `json:"primary_key"`
	Generated  bool   `json:"generated"`
	HasDefault bool   `json:"has_default"`
	Writable   bool   `json:"writable"`
	kind       string
	baseType   string
	maxChars   int64
}

type sqlDataTable struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	engine string
}

type sqlDataSchema struct {
	Table          sqlDataTable    `json:"table"`
	Columns        []sqlDataColumn `json:"columns"`
	PrimaryKey     []string        `json:"primary_key"`
	ReadOnlyReason string          `json:"read_only_reason"`
}

type sqlDataRow struct {
	Values         map[string]*string `json:"values"`
	RowToken       string             `json:"row_token,omitempty"`
	ReadOnlyReason string             `json:"read_only_reason,omitempty"`
	Truncated      bool               `json:"truncated,omitempty"`
}

type sqlRowSnapshot struct {
	Signature string
	Values    map[string]*string
}

type sqlDataQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// SQLData exposes metadata-whitelisted statements only. Arbitrary SQL remains a
// separate administrator feature; no request value is accepted as a SQL fragment.
func (m *DBManager) SQLData(p proto.DBDataPayload) (out map[string]any, err error) {
	unlock := m.lockDBData(p.Name)
	defer unlock()
	write := p.Op == "insert" || p.Op == "update" || p.Op == "delete"
	if !write && p.Op != "tables" && p.Op != "schema" && p.Op != "rows" && p.Op != "count" {
		return nil, fmt.Errorf("不支持的 SQL 数据操作 %q", p.Op)
	}
	c, revision, err := m.getDataConn(p.Name, p.Expected, write)
	if err != nil {
		return nil, err
	}
	if !sqlDataSupported(c.Type) {
		return nil, fmt.Errorf("该连接不支持可视化表格管理")
	}
	if isMySQLFamily(c.Type) && c.DBName == "" {
		return nil, fmt.Errorf("请先在 %s 连接中填写数据库名", dbTypeLabel(c.Type))
	}
	defer func() {
		if err != nil {
			err = redactSQLDataError(c, err)
		}
	}()
	db, err := sqlOpen(c)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), sqlDataTimeout)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return m.sqlDataOnConnection(ctx, conn, c, revision, p)
}

func redactSQLDataError(c proto.DBConn, err error) error {
	message := err.Error()
	if c.Password != "" {
		for _, secret := range []string{c.Password, url.QueryEscape(c.Password), url.PathEscape(c.Password), strings.TrimPrefix(url.UserPassword("", c.Password).String(), ":")} {
			message = strings.ReplaceAll(message, secret, "[密码已隐藏]")
		}
	}
	return fmt.Errorf("%s", message)
}

func sqlIdentifier(dialect, name string) string {
	switch dialect {
	case "mysql", "mariadb":
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	case "sqlserver":
		return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func sqlPlaceholder(dialect string, position int) string {
	switch dialect {
	case "mysql", "mariadb", "dm", "sqlite":
		return "?"
	case "postgresql":
		return fmt.Sprintf("$%d", position)
	case "sqlserver":
		return fmt.Sprintf("@p%d", position)
	}
	return fmt.Sprintf(":%d", position)
}

func sqlCatalogQuery(dialect string, single bool) string {
	switch dialect {
	case "postgresql", "sqlserver":
		schema := "current_schema()"
		if dialect == "sqlserver" {
			schema = "SCHEMA_NAME()"
		}
		q := "SELECT TABLE_NAME, TABLE_TYPE, '' FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA=" + schema
		if single {
			q += " AND TABLE_NAME=" + sqlPlaceholder(dialect, 1)
		}
		return q + " ORDER BY TABLE_NAME"
	case "mysql", "mariadb":
		q := "SELECT TABLE_NAME, TABLE_TYPE, COALESCE(ENGINE,'') FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA=DATABASE()"
		if single {
			q += " AND TABLE_NAME=?"
		}
		return q + " ORDER BY TABLE_NAME"
	case "sqlite":
		q := "SELECT name, UPPER(type), '' FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%'"
		if single {
			q += " AND name = ?"
		}
		return q + " ORDER BY name"
	case "dm":
		q := "SELECT o.OBJECT_NAME, o.OBJECT_TYPE, COALESCE(t.TEMPORARY,'N') FROM ALL_OBJECTS o LEFT JOIN ALL_TABLES t ON t.OWNER=o.OWNER AND t.TABLE_NAME=o.OBJECT_NAME WHERE o.OWNER=SYS_CONTEXT('USERENV','CURRENT_SCHEMA') AND o.OBJECT_TYPE IN ('TABLE','VIEW','MATERIALIZED VIEW')"
		if single {
			q += " AND o.OBJECT_NAME=?"
		}
		return q + " ORDER BY o.OBJECT_NAME, CASE WHEN o.OBJECT_TYPE='TABLE' THEN 1 ELSE 0 END"
	}
	q := "SELECT o.OBJECT_NAME, o.OBJECT_TYPE, NVL(t.TEMPORARY,'N') FROM USER_OBJECTS o LEFT JOIN USER_TABLES t ON t.TABLE_NAME=o.OBJECT_NAME WHERE o.OBJECT_TYPE IN ('TABLE','VIEW','MATERIALIZED VIEW')"
	if single {
		q += " AND o.OBJECT_NAME=:1"
	}
	return q + " ORDER BY o.OBJECT_NAME, CASE WHEN o.OBJECT_TYPE='TABLE' THEN 1 ELSE 0 END"
}

func sqlReadTables(ctx context.Context, q sqlDataQuerier, dialect, table string) ([]sqlDataTable, bool, error) {
	query := sqlCatalogQuery(dialect, table != "")
	var args []any
	if table != "" {
		args = append(args, table)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	tables := []sqlDataTable{}
	seen := map[string]bool{}
	limited := false
	for rows.Next() {
		var entry sqlDataTable
		var engine sql.NullString
		if err := rows.Scan(&entry.Name, &entry.Type, &engine); err != nil {
			return nil, false, err
		}
		entry.engine = engine.String
		if seen[entry.Name] {
			continue
		}
		if len(tables) >= sqlDataTableMax {
			limited = true
			break
		}
		seen[entry.Name] = true
		tables = append(tables, entry)
	}
	return tables, limited, rows.Err()
}

func loadSQLDataSchema(ctx context.Context, q sqlDataQuerier, dialect, table string) (sqlDataSchema, error) {
	schema := sqlDataSchema{Columns: []sqlDataColumn{}, PrimaryKey: []string{}}
	if table == "" || !utf8.ValidString(table) || strings.ContainsRune(table, 0) {
		return schema, fmt.Errorf("请选择有效的数据表")
	}
	tables, _, err := sqlReadTables(ctx, q, dialect, table)
	if err != nil {
		return schema, err
	}
	if len(tables) != 1 || tables[0].Name != table {
		return schema, fmt.Errorf("数据表不存在或不属于当前数据库/用户")
	}
	schema.Table = tables[0]
	if dialect == "sqlite" {
		if err := loadSQLiteColumnsAndKeys(ctx, q, &schema); err != nil {
			return schema, err
		}
	} else {
		rows, err := q.QueryContext(ctx, sqlColumnsQuery(dialect), table)
		if err != nil {
			return schema, err
		}
		for rows.Next() {
			var column sqlDataColumn
			var dataType, nullable, extra string
			var defaultValue sql.NullString
			var length sql.NullInt64
			if dialect != "oracle" {
				err = rows.Scan(&column.Name, &dataType, &column.DataType, &nullable, &defaultValue, &extra, &length)
				column.Generated = strings.Contains(strings.ToLower(extra), "auto_increment") || strings.Contains(strings.ToUpper(extra), "VIRTUAL GENERATED") || strings.Contains(strings.ToUpper(extra), "STORED GENERATED")
			} else {
				err = rows.Scan(&column.Name, &dataType, &nullable, &defaultValue, &extra, &length)
				column.DataType = dataType
				column.Generated = extra == "YES" || strings.Contains(strings.ToUpper(defaultValue.String), ".NEXTVAL")
			}
			if err != nil {
				rows.Close()
				return schema, err
			}
			if len(schema.Columns) >= sqlDataColumnMax {
				rows.Close()
				return schema, fmt.Errorf("数据表超过 %d 列，暂不支持可视化浏览", sqlDataColumnMax)
			}
			column.Nullable = nullable == "YES" || nullable == "Y"
			column.HasDefault = defaultValue.Valid || column.Generated
			baseType := strings.ToLower(strings.TrimSpace(dataType))
			if i := strings.IndexByte(baseType, '('); i >= 0 {
				baseType = strings.TrimSpace(baseType[:i])
			}
			column.baseType, column.maxChars = baseType, length.Int64
			column.kind = sqlColumnKind(dialect, dataType)
			column.Writable = !column.Generated && column.kind != "unsupported"
			schema.Columns = append(schema.Columns, column)
		}
		err = rows.Err()
		closeErr := rows.Close()
		if err != nil {
			return schema, err
		}
		if closeErr != nil {
			return schema, closeErr
		}
		if len(schema.Columns) == 0 {
			return schema, fmt.Errorf("无法读取表字段")
		}
		if dialect == "dm" {
			if idRows, idErr := q.QueryContext(ctx, dmIdentityColumnsQuery, table); idErr == nil {
				for idRows.Next() {
					var idName string
					if idRows.Scan(&idName) == nil {
						for i := range schema.Columns {
							if schema.Columns[i].Name == idName {
								schema.Columns[i].Generated = true
								schema.Columns[i].HasDefault = true
								schema.Columns[i].Writable = false
							}
						}
					}
				}
				_ = idRows.Close()
			}
		}
		keys, err := q.QueryContext(ctx, sqlPrimaryKeyQuery(dialect), table)
		if err != nil {
			return schema, err
		}
		for keys.Next() {
			var name string
			if err := keys.Scan(&name); err != nil {
				keys.Close()
				return schema, err
			}
			found := false
			for i := range schema.Columns {
				if schema.Columns[i].Name == name {
					schema.Columns[i].PrimaryKey = true
					found = true
					break
				}
			}
			if !found {
				schema.ReadOnlyReason = "主键包含不可读取的字段，仅支持浏览"
			}
			schema.PrimaryKey = append(schema.PrimaryKey, name)
		}
		err = keys.Err()
		closeErr = keys.Close()
		if err != nil {
			return schema, err
		}
		if closeErr != nil {
			return schema, closeErr
		}
	}
	if len(schema.PrimaryKey) == 0 {
		schema.ReadOnlyReason = "没有可验证的主键，仅支持浏览"
	}
	if isMySQLFamily(dialect) && !strings.EqualFold(schema.Table.engine, "InnoDB") {
		schema.ReadOnlyReason = "可视化写入需要 InnoDB 事务表"
	}
	if (dialect == "oracle" || dialect == "dm") && schema.Table.engine == "Y" {
		schema.ReadOnlyReason = "临时表仅支持浏览"
	}
	for _, column := range schema.Columns {
		if column.PrimaryKey && column.kind == "unsupported" {
			schema.ReadOnlyReason = "主键类型不支持安全定位，仅支持浏览"
		}
	}
	if schema.Table.Type != "TABLE" && schema.Table.Type != "BASE TABLE" {
		schema.ReadOnlyReason = "视图仅支持浏览"
	}
	return schema, nil
}

func (s sqlDataSchema) response() map[string]any {
	return map[string]any{"table": s.Table.Name, "table_type": s.Table.Type, "columns": s.Columns, "primary_key": s.PrimaryKey, "read_only_reason": s.ReadOnlyReason}
}

func (s sqlDataSchema) signature() string {
	data, _ := json.Marshal(struct {
		Schema sqlDataSchema
		Engine string
	}{s, s.Table.engine})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (m *DBManager) sqlDataOnConnection(ctx context.Context, conn *sql.Conn, c proto.DBConn, revision string, p proto.DBDataPayload) (map[string]any, error) {
	if p.Op == "tables" {
		tables, limited, err := sqlReadTables(ctx, conn, c.Type, "")
		if err != nil {
			return nil, err
		}
		return map[string]any{"tables": tables, "limited": limited, "has_more": limited, "expected": revision}, nil
	}
	if p.Op == "insert" || p.Op == "update" || p.Op == "delete" {
		return m.sqlDataMutate(ctx, conn, c, revision, p)
	}
	schema, err := loadSQLDataSchema(ctx, conn, c.Type, p.Table)
	if err != nil {
		return nil, err
	}
	if p.Op == "count" {
		query, args, err := sqlDataCountQuery(c.Type, schema, p)
		if err != nil {
			return nil, err
		}
		var total int64
		if err := conn.QueryRowContext(ctx, query, args...).Scan(&total); err != nil {
			return nil, err
		}
		return map[string]any{"table": schema.Table.Name, "total": total, "expected": revision}, nil
	}
	out := schema.response()
	out["expected"] = revision
	if p.Op == "schema" {
		return out, nil
	}
	if p.Op != "rows" {
		return nil, fmt.Errorf("不支持的 SQL 数据操作")
	}
	limit := p.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > sqlDataPageMax || p.Offset < 0 || p.Offset > sqlDataOffsetMax {
		return nil, fmt.Errorf("每页行数需为 1-%d，分页位置需为 0-%d", sqlDataPageMax, sqlDataOffsetMax)
	}
	query, args, err := sqlDataRowsQuery(c.Type, schema, p, limit)
	if err != nil {
		return nil, err
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []sqlDataRow{}
	more, used := false, 0
	for rows.Next() {
		if len(data) == limit {
			more = true
			break
		}
		row, err := scanSQLDataRow(rows, schema, c.Type == "oracle" || c.Type == "sqlserver")
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		if used+len(encoded) > sqlDataResponseMax {
			more = true
			break
		}
		used += len(encoded)
		if row.ReadOnlyReason == "" {
			snapshot := sqlRowSnapshot{Signature: schema.signature(), Values: cloneSQLValues(row.Values)}
			token, err := m.issueDBDataToken(c.Name, revision, "sql-row", schema.Table.Name, snapshot)
			if err != nil {
				row.ReadOnlyReason = err.Error()
			} else {
				row.RowToken = token
			}
		}
		data = append(data, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out["rows"], out["offset"], out["limit"], out["has_more"], out["next_offset"] = data, p.Offset, limit, more, p.Offset+len(data)
	return out, nil
}

func (m *DBManager) sqlDataMutate(ctx context.Context, conn *sql.Conn, c proto.DBConn, revision string, p proto.DBDataPayload) (map[string]any, error) {
	var snapshot sqlRowSnapshot
	if p.Op == "update" || p.Op == "delete" {
		cached, err := m.takeDBDataToken(p.RowToken, c.Name, revision, "sql-row", p.Table)
		if err != nil {
			return nil, err
		}
		var ok bool
		snapshot, ok = cached.(sqlRowSnapshot)
		if !ok {
			return nil, fmt.Errorf("行快照类型无效，请重新读取")
		}
	}
	// Use one physical connection: strict mode must apply to the transaction,
	// preventing permissive MySQL configurations from silently truncating input.
	if isMySQLFamily(c.Type) {
		if _, err := conn.ExecContext(ctx, "SET SESSION sql_mode = CONCAT_WS(',', NULLIF(@@SESSION.sql_mode, ''), 'STRICT_ALL_TABLES')"); err != nil {
			return nil, err
		}
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	schema, err := loadSQLDataSchema(ctx, tx, c.Type, p.Table)
	if err != nil {
		return nil, err
	}
	if schema.ReadOnlyReason != "" {
		return nil, fmt.Errorf("%s", schema.ReadOnlyReason)
	}
	var where string
	var keyArgs []any
	if p.Op == "update" || p.Op == "delete" {
		if snapshot.Signature != schema.signature() {
			return nil, fmt.Errorf("表结构已变化，请重新读取数据")
		}
		where, keyArgs, err = sqlDataPrimaryWhere(c.Type, schema, snapshot.Values, 0)
		if err != nil {
			return nil, err
		}
		from, lock := sqlIdentifier(c.Type, schema.Table.Name), " FOR UPDATE"
		if c.Type == "sqlserver" {
			from, lock = from+" WITH (UPDLOCK, ROWLOCK, HOLDLOCK)", ""
		} else if c.Type == "sqlite" {
			lock = ""
		}
		query := "SELECT " + sqlDataSelectColumns(c.Type, schema) + " FROM " + from + " WHERE " + where + lock
		rows, err := tx.QueryContext(ctx, query, keyArgs...)
		if err != nil {
			return nil, err
		}
		if !rows.Next() {
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("该行已删除或主键已变化，请重新读取")
		}
		current, err := scanSQLDataRow(rows, schema, false)
		if err != nil {
			rows.Close()
			return nil, err
		}
		multiple := rows.Next()
		readErr := rows.Err()
		closeErr := rows.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if multiple {
			return nil, fmt.Errorf("主键匹配了多行，已取消操作")
		}
		if current.ReadOnlyReason != "" || !reflect.DeepEqual(snapshot.Values, current.Values) {
			return nil, fmt.Errorf("该行已被其他操作修改，请重新读取后再试")
		}
	}
	query, args, err := sqlDataMutationQuery(c.Type, schema, p, snapshot.Values)
	if err != nil {
		return nil, err
	}
	if p.Op == "update" {
		unchanged := true
		for name, value := range p.Values {
			if !equalSQLCell(value, snapshot.Values[name]) {
				unchanged = false
				break
			}
		}
		if unchanged {
			return map[string]any{"affected": int64(0), "unchanged": true, "expected": revision}, nil
		}
	}
	if c.Type == "sqlserver" {
		if err := checkSQLServerText(ctx, tx, schema, p.Values); err != nil {
			return nil, err
		}
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, fmt.Errorf("预期操作 1 行，实际影响 %d 行，已回滚；请重新读取", affected)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("事务提交失败，请核实数据库状态后重新读取: %w", err)
	}
	return map[string]any{"affected": affected, "expected": revision}, nil
}

func sqlDataMutationQuery(dialect string, schema sqlDataSchema, p proto.DBDataPayload, original map[string]*string) (string, []any, error) {
	columns := map[string]sqlDataColumn{}
	for _, column := range schema.Columns {
		columns[column.Name] = column
	}
	var names []string
	for name := range p.Values {
		column, ok := columns[name]
		if !ok || !column.Writable {
			return "", nil, fmt.Errorf("字段 %q 不存在、由数据库生成或不支持写入", name)
		}
		if p.Op == "update" && column.PrimaryKey {
			return "", nil, fmt.Errorf("可视化编辑不允许修改主键 %q", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	table := sqlIdentifier(dialect, schema.Table.Name)
	var args []any
	var fields, binds []string
	for _, name := range names {
		column := columns[name]
		value, bind, err := sqlDataBind(dialect, column, p.Values[name], len(args)+1)
		if err != nil {
			return "", nil, err
		}
		args = append(args, value)
		fields, binds = append(fields, sqlIdentifier(dialect, name)), append(binds, bind)
	}
	switch p.Op {
	case "insert":
		if len(names) == 0 {
			switch dialect {
			case "mysql", "mariadb":
				return "INSERT INTO " + table + " () VALUES ()", nil, nil
			case "postgresql", "sqlserver", "sqlite":
				return "INSERT INTO " + table + " DEFAULT VALUES", nil, nil
			}
			return "INSERT INTO " + table + " (" + sqlIdentifier(dialect, schema.Columns[0].Name) + ") VALUES (DEFAULT)", nil, nil
		}
		return "INSERT INTO " + table + " (" + strings.Join(fields, ", ") + ") VALUES (" + strings.Join(binds, ", ") + ")", args, nil
	case "update", "delete":
		where, keyArgs, err := sqlDataPrimaryWhere(dialect, schema, original, len(args))
		if err != nil {
			return "", nil, err
		}
		if p.Op == "delete" {
			if len(names) > 0 {
				return "", nil, fmt.Errorf("删除操作不接受字段值")
			}
			return "DELETE FROM " + table + " WHERE " + where, keyArgs, nil
		}
		if len(names) == 0 {
			return "", nil, fmt.Errorf("请至少修改一个可写字段")
		}
		var sets []string
		for i := range fields {
			sets = append(sets, fields[i]+"="+binds[i])
		}
		return "UPDATE " + table + " SET " + strings.Join(sets, ", ") + " WHERE " + where, append(args, keyArgs...), nil
	}
	return "", nil, fmt.Errorf("不支持的数据写入操作")
}
