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
	sqlConnTimeout = 8 * time.Second
	sqlQueryMax    = 500 // 返回行数上限
)

func sqlOpen(c proto.DBConn) (*sql.DB, error) {
	var driver, dsn string
	switch c.Type {
	case "mysql":
		driver = "mysql"
		cfg := mysql.NewConfig()
		cfg.User, cfg.Passwd, cfg.DBName = c.User, c.Password, c.DBName
		cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
		cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = sqlConnTimeout, 15*time.Second, 15*time.Second
		cfg.Params = map[string]string{"charset": "utf8mb4"}
		dsn = cfg.FormatDSN()
	case "oracle":
		driver = "oracle"
		dsn = goora.BuildUrl(c.Host, c.Port, c.DBName, c.User, c.Password, nil)
	case "dm":
		if err := validateDMConn(c); err != nil {
			return nil, err
		}
		driver = "dm"
		dsn = dmDSN(c)
	default:
		return nil, fmt.Errorf("非 SQL 类型 %q", c.Type)
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	db.SetConnMaxLifetime(time.Minute)
	return db, nil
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
	if c.Type == "oracle" {
		q = "SELECT banner FROM v$version WHERE ROWNUM=1"
	} else if c.Type == "dm" {
		q = "SELECT BANNER FROM V$VERSION"
	}
	_ = db.QueryRowContext(ctx, q).Scan(&ver)
	return map[string]any{
		"ok": true, "latency_ms": time.Since(start).Milliseconds(), "version": ver,
	}, nil
}

func isReadQuery(q string) bool {
	keyword := sqlStatementKeyword(q)
	for _, p := range []string{"SELECT", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "WITH", "PRAGMA"} {
		if keyword == p {
			return true
		}
	}
	return false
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
	db, err := sqlOpen(c)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return runSQLStatement(ctx, db, query, sqlQueryMax)
}

type sqlStatementRunner interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func runSQLStatement(ctx context.Context, db sqlStatementRunner, query string, rowLimit int) (map[string]any, error) {
	if !isReadQuery(query) {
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
			row[i] = cellToString(v)
		}
		out = append(out, row)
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
	case []byte:
		return string(x)
	case time.Time:
		return x.Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprintf("%v", x)
	}
}
