package agent

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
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
		// user:pass@tcp(host:port)/db?timeout=..&parseTime=true
		dsn = fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?timeout=%s&readTimeout=15s&charset=utf8mb4",
			c.User, c.Password, c.Host, c.Port, c.DBName, sqlConnTimeout)
	case "oracle":
		driver = "oracle"
		dsn = goora.BuildUrl(c.Host, c.Port, c.DBName, c.User, c.Password, nil)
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

func sqlPing(c proto.DBConn) (map[string]any, error) {
	db, err := sqlOpen(c)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	defer db.Close()
	start := time.Now()
	pingErr := db.Ping()
	if pingErr != nil {
		return map[string]any{"ok": false, "error": pingErr.Error()}, nil
	}
	ver := ""
	q := "SELECT VERSION()"
	if c.Type == "oracle" {
		q = "SELECT banner FROM v$version WHERE ROWNUM=1"
	}
	_ = db.QueryRow(q).Scan(&ver)
	return map[string]any{
		"ok": true, "latency_ms": time.Since(start).Milliseconds(), "version": ver,
	}, nil
}

func isReadQuery(q string) bool {
	t := strings.ToUpper(strings.TrimSpace(q))
	for _, p := range []string{"SELECT", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "WITH", "PRAGMA"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func sqlQuery(c proto.DBConn, query string) (map[string]any, error) {
	query = strings.TrimSpace(strings.TrimRight(query, ";"))
	if query == "" {
		return nil, fmt.Errorf("请输入 SQL")
	}
	db, err := sqlOpen(c)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	if !isReadQuery(query) {
		// 非查询语句用 Exec，返回受影响行数
		res, err := db.Exec(query)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		return map[string]any{"affected": n, "text": fmt.Sprintf("执行成功，影响 %d 行", n)}, nil
	}

	rows, err := db.Query(query)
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
		if len(out) >= sqlQueryMax {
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
