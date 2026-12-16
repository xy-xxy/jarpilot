package agent

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"

	"jarpilot/internal/proto"
)

const (
	sqlBatchMaxStatements = 200
	sqlBatchMaxBytes      = 1 << 20
	sqlBatchTimeout       = 180 * time.Second
	sqlBatchIOTimeout     = 190 * time.Second
)

// splitSQLStatements separates ordinary SQL statements without treating
// semicolons inside strings, quoted identifiers, or comments as delimiters.
// Procedural blocks and client-side DELIMITER commands are rejected later.
// Quoting differs by database: only MySQL has # comments and backslash escapes
// in every string, only PostgreSQL has dollar quotes, only SQL Server [names].
func splitSQLStatements(dialect, script string) ([]string, error) {
	mysql, postgres, sqlServer := isMySQLFamily(dialect), dialect == "postgresql", dialect == "sqlserver"
	var statements []string
	var current strings.Builder
	var quote byte
	lineComment, hasSQL, escapes := false, false, false
	blockComment := 0
	flush := func() {
		if hasSQL {
			statements = append(statements, strings.TrimSpace(current.String()))
		}
		current.Reset()
		hasSQL = false
	}
	at := func(i int) byte {
		if i < 0 || i >= len(script) {
			return 0
		}
		return script[i]
	}
	for i := 0; i < len(script); i++ {
		ch := script[i]
		if quote != 0 {
			current.WriteByte(ch)
			if ch == '\\' && escapes && i+1 < len(script) {
				i++
				current.WriteByte(script[i])
			} else if ch == quote {
				if at(i+1) == quote {
					i++
					current.WriteByte(script[i])
				} else {
					quote = 0
				}
			}
			continue
		}
		if lineComment {
			current.WriteByte(ch)
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment > 0 {
			current.WriteByte(ch)
			if ch == '*' && at(i+1) == '/' {
				i++
				current.WriteByte('/')
				blockComment--
			} else if ch == '/' && at(i+1) == '*' && (postgres || sqlServer) { // nested
				i++
				current.WriteByte('*')
				blockComment++
			}
			continue
		}
		dashes := ch == '-' && at(i+1) == '-' && (!mysql || i == 0 || unicode.IsSpace(rune(script[i-1])) || i+2 < len(script) && unicode.IsSpace(rune(script[i+2])))
		if dashes || ch == '#' && mysql {
			lineComment = true
			current.WriteByte(ch)
			if dashes {
				i++
				current.WriteByte('-')
			}
			continue
		}
		if ch == '/' && at(i+1) == '*' {
			blockComment = 1
			current.WriteString("/*")
			i++
			continue
		}
		if ch == ';' {
			flush()
			continue
		}
		if ch == '$' && postgres && !sqlWordByte(at(i-1)) {
			if tag := postgresDollarTag(script[i:]); tag != "" {
				end := strings.Index(script[i+len(tag):], tag)
				if end < 0 {
					return nil, fmt.Errorf("SQL 中的 %s 引号未闭合", tag)
				}
				end += 2 * len(tag)
				current.WriteString(script[i : i+end])
				hasSQL = true
				i += end - 1
				continue
			}
		}
		if ch == '\'' || ch == '"' || ch == '`' && !sqlServer && !postgres {
			quote = ch
			prefix := at(i - 1)
			escapes = mysql && ch != '`' || postgres && ch == '\'' && (prefix == 'e' || prefix == 'E') && !sqlWordByte(at(i-2))
		} else if ch == '[' && sqlServer {
			quote, escapes = ']', false
		}
		if !unicode.IsSpace(rune(ch)) {
			hasSQL = true
		}
		current.WriteByte(ch)
	}
	if quote != 0 || blockComment > 0 {
		return nil, fmt.Errorf("SQL 中的引号或注释未闭合")
	}
	flush()
	return statements, nil
}

func sqlWordByte(ch byte) bool {
	return ch == '_' || ch == '$' || ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= 0x80
}

// postgresDollarTag returns the opening $tag$ at the start of text, if any.
func postgresDollarTag(text string) string {
	for i := 1; i < len(text); i++ {
		ch := text[i]
		if ch == '$' {
			return text[:i+1]
		}
		if !sqlWordByte(ch) || i == 1 && ch >= '0' && ch <= '9' {
			return ""
		}
	}
	return ""
}

func sqlStatementKeyword(statement string) string {
	for i := 0; i < len(statement); {
		if unicode.IsSpace(rune(statement[i])) {
			i++
			continue
		}
		if strings.HasPrefix(statement[i:], "--") || statement[i] == '#' {
			if end := strings.IndexByte(statement[i:], '\n'); end >= 0 {
				i += end + 1
				continue
			}
			return ""
		}
		if strings.HasPrefix(statement[i:], "/*") {
			if end := strings.Index(statement[i+2:], "*/"); end >= 0 {
				i += end + 4
				continue
			}
			return ""
		}
		start := i
		for i < len(statement) && ((statement[i] >= 'A' && statement[i] <= 'Z') || (statement[i] >= 'a' && statement[i] <= 'z')) {
			i++
		}
		return strings.ToUpper(statement[start:i])
	}
	return ""
}

func sqlBatchQuery(c proto.DBConn, script string) (result map[string]any, err error) {
	defer func() {
		if err != nil {
			err = redactSQLDataError(c, err)
		}
	}()
	statements, err := prepareSQLBatch(c.Type, script)
	if err != nil {
		return nil, err
	}
	db, err := sqlOpenWithTimeout(c, sqlBatchIOTimeout)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), sqlBatchTimeout)
	defer cancel()
	return runSQLBatch(ctx, db, c.Type, statements)
}

func prepareSQLBatch(dialect, script string) ([]string, error) {
	if len(script) > sqlBatchMaxBytes {
		return nil, fmt.Errorf("SQL 脚本不能超过 1 MiB")
	}
	if strings.Contains(script, "/*!") {
		return nil, fmt.Errorf("批量事务不接受 MySQL 可执行注释，请单独执行")
	}
	statements, err := splitSQLStatements(dialect, script)
	if err != nil {
		return nil, err
	}
	if len(statements) < 2 || len(statements) > sqlBatchMaxStatements {
		return nil, fmt.Errorf("批量事务需要 2–%d 条 SQL", sqlBatchMaxStatements)
	}
	for i, statement := range statements {
		if dialect == "sqlite" {
			if err := validateSQLiteStatement(statement); err != nil {
				return nil, err
			}
		}
		switch sqlStatementKeyword(statement) {
		case "SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "INSERT", "UPDATE", "DELETE", "MERGE":
		default:
			return nil, fmt.Errorf("第 %d 条 SQL 不支持批量事务；建表、删表、事务控制和存储过程等可能无法回滚，请单独执行", i+1)
		}
	}
	return statements, nil
}

func runSQLBatch(ctx context.Context, db *sql.DB, dialect string, statements []string) (map[string]any, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	results := make([]map[string]any, 0, len(statements))
	rowsReturned := 0
	for i, statement := range statements {
		entry, runErr := runSQLStatement(ctx, tx, dialect, statement, sqlQueryMax-rowsReturned)
		if runErr != nil {
			rollbackErr := tx.Rollback()
			if rollbackErr != nil {
				return nil, fmt.Errorf("第 %d 条 SQL 失败: %v；回滚状态无法确认: %w", i+1, runErr, rollbackErr)
			}
			return nil, fmt.Errorf("第 %d 条 SQL 失败，前 %d 条已回滚: %w", i+1, i, runErr)
		}
		if rows, ok := entry["rows"].([][]string); ok {
			rowsReturned += len(rows)
		}
		results = append(results, entry)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交事务失败，数据库提交状态需核查: %w", err)
	}
	return map[string]any{"results": results}, nil
}
