package agent

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	goora "github.com/sijms/go-ora/v2"

	"jarpilot/internal/proto"
)

const (
	sqlConnTimeout      = 8 * time.Second
	sqlDefaultIOTimeout = 15 * time.Second
	sqlSingleTimeout    = 55 * time.Second
	sqlSingleIOTimeout  = 60 * time.Second
	sqlQueryMax         = 500 // 返回行数上限
)

func mysqlDSN(c proto.DBConn, ioTimeout time.Duration) string {
	if ioTimeout <= 0 {
		ioTimeout = sqlDefaultIOTimeout
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = c.User, c.Password, c.DBName
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = sqlConnTimeout, ioTimeout, ioTimeout
	cfg.Params = map[string]string{"charset": "utf8mb4"}
	return cfg.FormatDSN()
}

func dmDSNWithTimeout(c proto.DBConn, ioTimeout time.Duration) string {
	dsn := dmDSN(c)
	if ioTimeout <= 0 {
		ioTimeout = sqlDefaultIOTimeout
	}
	sec := int((ioTimeout + time.Second - 1) / time.Second)
	if q := strings.LastIndexByte(dsn, '?'); q >= 0 {
		return dsn[:q+1] + strings.Replace(dsn[q+1:], "socketTimeout=15", "socketTimeout="+strconv.Itoa(sec), 1)
	}
	return dsn
}

func sqlOpen(c proto.DBConn) (*sql.DB, error) {
	return sqlOpenWithTimeout(c, sqlDefaultIOTimeout)
}

func sqlOpenWithTimeout(c proto.DBConn, ioTimeout time.Duration) (*sql.DB, error) {
	if ioTimeout <= 0 {
		ioTimeout = sqlDefaultIOTimeout
	}
	var driver, dsn string
	switch c.Type {
	case "mysql", "mariadb":
		driver = "mysql"
		dsn = mysqlDSN(c, ioTimeout)
	case "sqlite":
		if _, err := checkSQLiteExistingFile(c.DBName); err != nil {
			return nil, err
		}
		if !sqliteDriverAvailable {
			return nil, fmt.Errorf("32 位 Windows Agent 暂不内置 SQLite 查询引擎，请使用 64 位 Agent")
		}
		dsn, err := sqliteFileURI(c.DBName)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), sqlConnTimeout)
		defer cancel()
		return openSQLiteDB(ctx, dsn)
	case "oracle":
		driver = "oracle"
		dsn = goora.BuildUrl(c.Host, c.Port, c.DBName, c.User, c.Password, nil)
	case "dm":
		if err := validateDMConn(c); err != nil {
			return nil, err
		}
		driver = "dm"
		dsn = dmDSNWithTimeout(c, ioTimeout)
	case "postgresql", "sqlserver":
		open := newPostgresConnector
		if c.Type == "sqlserver" {
			open = newSQLServerConnector
		}
		connector, err := open(c)
		if err != nil {
			return nil, err
		}
		return boundSQLPool(sql.OpenDB(connector)), nil
	default:
		return nil, fmt.Errorf("非 SQL 类型 %q", c.Type)
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	return boundSQLPool(db), nil
}

func boundSQLPool(db *sql.DB) *sql.DB {
	db.SetMaxOpenConns(2)
	db.SetConnMaxLifetime(time.Minute)
	return db
}

func validateDMConn(c proto.DBConn) error {
	if strings.ContainsAny(c.User, ":\r\n\x00") || strings.ContainsAny(c.Password, "\r\n\x00") {
		return fmt.Errorf("达梦用户名或密码包含驱动不支持的控制字符/分隔符")
	}
	if strings.ContainsAny(c.DBName, "&?#\r\n\x00") {
		return fmt.Errorf("达梦 Schema 名称包含连接串保留字符")
	}
	return nil
}

func sqlPing(c proto.DBConn) (map[string]any, error) {
	if c.Type == "sqlite" && !sqliteDriverAvailable {
		return sqlitePingHeaderOnly(c)
	}
	db, err := sqlOpen(c)
	if err != nil {
		return map[string]any{"ok": false, "error": redactSQLDataError(c, err).Error()}, nil
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	pingErr := db.PingContext(ctx)
	if pingErr != nil {
		return map[string]any{"ok": false, "error": redactSQLDataError(c, pingErr).Error()}, nil
	}
	ver := ""
	q := "SELECT VERSION()"
	switch c.Type {
	case "oracle":
		q = "SELECT banner FROM v$version WHERE ROWNUM=1"
	case "dm":
		q = "SELECT BANNER FROM V$VERSION"
	case "postgresql":
		q = "SHOW server_version"
	case "sqlserver":
		q = "SELECT @@VERSION"
	case "sqlite":
		var schemaVer int
		if schemaErr := db.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&schemaVer); schemaErr != nil {
			return map[string]any{"ok": false, "error": redactSQLDataError(c, schemaErr).Error()}, nil
		}
		q = "SELECT 'SQLite ' || sqlite_version()"
	}
	_ = db.QueryRowContext(ctx, q).Scan(&ver)
	ver = strings.TrimSpace(strings.SplitN(ver, "\n", 2)[0])
	return map[string]any{
		"ok": true, "latency_ms": time.Since(start).Milliseconds(), "version": ver,
	}, nil
}

// isReadQuery reports whether a statement may return rows.
func isReadQuery(dialect, q string) bool {
	keyword := sqlStatementKeyword(q)
	for _, p := range []string{"SELECT", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "WITH", "PRAGMA"} {
		if keyword == p {
			return true
		}
	}
	// SQL Server has no SHOW or DESC; sp_help and friends replace them.
	return dialect == "sqlserver" && (keyword == "EXEC" || keyword == "EXECUTE") || dialect == "postgresql" && (keyword == "TABLE" || keyword == "VALUES")
}

func sqlQuery(c proto.DBConn, query string) (result map[string]any, err error) {
	defer func() {
		if err != nil {
			err = redactSQLDataError(c, err)
		}
	}()
	query = strings.TrimSpace(strings.TrimRight(query, ";"))
	if query == "" {
		return nil, fmt.Errorf("请输入 SQL")
	}
	if c.Type == "sqlite" {
		if err := validateSQLiteStatement(query); err != nil {
			return nil, err
		}
	}
	db, err := sqlOpenWithTimeout(c, sqlSingleIOTimeout)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), sqlSingleTimeout)
	defer cancel()
	return runSQLStatement(ctx, db, c.Type, query, sqlQueryMax)
}

type sqlStatementRunner interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func runSQLStatement(ctx context.Context, db sqlStatementRunner, dialect, query string, rowLimit int) (map[string]any, error) {
	if dialect == "sqlserver" && sqlStatementKeyword(query) == "MERGE" && !strings.HasSuffix(query, ";") {
		query += ";" // the only statement SQL Server requires it for
	}
	if !isReadQuery(dialect, query) {
		// 非查询语句用 Exec，返回受影响行数
		res, err := db.ExecContext(ctx, query)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		return map[string]any{"affected": n, "text": fmt.Sprintf("执行成功，影响 %d 行", n)}, nil
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	results := dialect == "sqlserver" // the only one with several result sets here
	for results && len(cols) == 0 && rows.NextResultSet() {
		if cols, err = rows.Columns(); err != nil {
			return nil, err
		}
	}
	if len(cols) == 0 { // EXEC or WITH … INSERT without a result set
		for rows.Next() {
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return map[string]any{"text": "执行成功"}, nil
	}
	kinds := sqlColumnTypeNames(dialect, rows, len(cols))
	out := [][]string{}
	truncated := false
	for rows.Next() {
		if len(out) >= rowLimit {
			truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]string, len(cols))
		for i, v := range vals {
			row[i] = sqlCell(kinds[i], v)
		}
		out = append(out, row)
	}
	// Later result sets are not shown, but their errors must not be lost.
	for results && !truncated && rows.NextResultSet() {
		for rows.Next() {
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"columns": cols, "rows": out, "truncated": truncated}, nil
}

func cellToString(v any) string {
	switch x := v.(type) {
	case nil:
		return "(null)"
	case time.Time:
		return x.Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprintf("%v", x)
	}
}
