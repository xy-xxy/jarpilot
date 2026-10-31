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

const sqlBatchMaxStatements = 20

// splitSQLStatements separates ordinary SQL statements without treating
// semicolons inside strings, quoted identifiers, or comments as delimiters.
// Procedural blocks and client-side DELIMITER commands are rejected later.
func splitSQLStatements(script string) ([]string, error) {
	var statements []string
	var current strings.Builder
	var quote byte
	lineComment, blockComment, hasSQL := false, false, false
	flush := func() {
		if hasSQL {
			statements = append(statements, strings.TrimSpace(current.String()))
		}
		current.Reset()
		hasSQL = false
	}
	for i := 0; i < len(script); i++ {
		ch := script[i]
		if quote != 0 {
			current.WriteByte(ch)
			if ch == '\\' && i+1 < len(script) {
				i++
				current.WriteByte(script[i])
			} else if ch == quote {
				if i+1 < len(script) && script[i+1] == quote {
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
		if blockComment {
			current.WriteByte(ch)
			if ch == '*' && i+1 < len(script) && script[i+1] == '/' {
				i++
				current.WriteByte('/')
				blockComment = false
			}
			continue
		}
		if ch == '-' && i+1 < len(script) && script[i+1] == '-' && (i == 0 || unicode.IsSpace(rune(script[i-1])) || i+2 < len(script) && unicode.IsSpace(rune(script[i+2]))) || ch == '#' {
			lineComment = true
			current.WriteByte(ch)
			if ch == '-' {
				i++
				current.WriteByte('-')
			}
			continue
		}
		if ch == '/' && i+1 < len(script) && script[i+1] == '*' {
			blockComment = true
			current.WriteString("/*")
			i++
			continue
		}
		if ch == ';' {
			flush()
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
		}
		if !unicode.IsSpace(rune(ch)) {
			hasSQL = true
		}
		current.WriteByte(ch)
	}
	if quote != 0 || blockComment {
		return nil, fmt.Errorf("SQL 中的引号或注释未闭合")
	}
	flush()
	return statements, nil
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
	statements, err := prepareSQLBatch(script)
	if err != nil {
		return nil, err
	}
	db, err := sqlOpen(c)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	return runSQLBatch(ctx, db, statements)
}

func prepareSQLBatch(script string) ([]string, error) {
	if len(script) > 65536 {
		return nil, fmt.Errorf("SQL 脚本不能超过 65536 字节")
	}
	if strings.Contains(script, "/*!") {
		return nil, fmt.Errorf("批量事务不接受 MySQL 可执行注释，请单独执行")
	}
	statements, err := splitSQLStatements(script)
	if err != nil {
		return nil, err
	}
	if len(statements) < 2 || len(statements) > sqlBatchMaxStatements {
		return nil, fmt.Errorf("批量事务需要 2–%d 条 SQL", sqlBatchMaxStatements)
	}
	for i, statement := range statements {
		switch sqlStatementKeyword(statement) {
		case "SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "INSERT", "UPDATE", "DELETE", "MERGE":
		default:
			return nil, fmt.Errorf("第 %d 条 SQL 不支持批量事务；建表、删表、事务控制和存储过程等可能无法回滚，请单独执行", i+1)
		}
	}
	return statements, nil
}

func runSQLBatch(ctx context.Context, db *sql.DB, statements []string) (map[string]any, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	results := make([]map[string]any, 0, len(statements))
	rowsReturned := 0
	for i, statement := range statements {
		entry, runErr := runSQLStatement(ctx, tx, statement, sqlQueryMax-rowsReturned)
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
