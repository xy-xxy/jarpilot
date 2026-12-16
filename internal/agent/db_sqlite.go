package agent

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"

	"jarpilot/internal/proto"
)

const errSQLiteForbiddenStmt = "SQLite 安全策略禁止执行 ATTACH、DETACH、VACUUM INTO 或加载外部扩展"

func isWindowsDriveAbsPath(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	c := raw[0]
	if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) || raw[1] != ':' {
		return false
	}
	return raw[2] == '\\' || raw[2] == '/'
}

func validateSQLitePath(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("请填写 SQLite 数据库文件绝对路径")
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return fmt.Errorf("SQLite 文件路径不能包含控制字符")
	}
	if strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("SQLite 文件路径不能包含 ? 或 # 参数字符")
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//") {
		return fmt.Errorf("SQLite 文件路径不支持 UNC 网络共享路径，仅允许本机绝对路径")
	}
	if strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, "\\") {
		return fmt.Errorf("SQLite 文件路径不能以目录分隔符结尾")
	}
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == "." || seg == ".." {
			return fmt.Errorf("SQLite 文件路径不能包含相对路径段 . 或 ..")
		}
	}
	if runtime.GOOS == "windows" {
		if !isWindowsDriveAbsPath(raw) || !filepath.IsAbs(raw) {
			return fmt.Errorf("SQLite 文件路径必须为本机绝对路径")
		}
	} else {
		if len(raw) < 2 || raw[0] != '/' || raw[1] == '/' || !filepath.IsAbs(raw) {
			return fmt.Errorf("SQLite 文件路径必须为本机绝对路径")
		}
	}
	switch strings.ToLower(filepath.Base(raw)) {
	case "dbconns.yaml", "agent.yaml", "machine_env.json":
		return fmt.Errorf("禁止将 Agent 配置文件作为 SQLite 数据库打开")
	}
	return nil
}

func resolvePhysicalPath(p string) (string, error) {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved), nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if linfo, lerr := os.Lstat(clean); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("SQLite 路径包含无效或悬空的符号链接")
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			out := filepath.Clean(resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return filepath.Clean(out), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		if linfo, lerr := os.Lstat(cur); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("SQLite 路径包含无效或悬空的符号链接")
		}
	}
}

func isPathWithinDir(target, dir string) bool {
	cleanTarget := filepath.Clean(target)
	cleanDir := filepath.Clean(dir)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		cleanTarget = strings.ToLower(cleanTarget)
		cleanDir = strings.ToLower(cleanDir)
	}
	if cleanTarget == cleanDir {
		return true
	}
	prefix := cleanDir
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(cleanTarget, prefix)
}

func (m *DBManager) protectedConfigPaths() []string {
	if m.path == "" {
		return nil
	}
	base := filepath.Dir(m.path)
	return []string{
		m.path,
		filepath.Join(base, "dbconns.yaml"),
		filepath.Join(base, "agent.yaml"),
		filepath.Join(base, "machine_env.json"),
	}
}

func (m *DBManager) validateSQLiteTarget(raw string) error {
	if err := validateSQLitePath(raw); err != nil {
		return err
	}
	clean := filepath.Clean(raw)
	if m.path != "" {
		dataDir := filepath.Clean(filepath.Dir(m.path))
		if isPathWithinDir(clean, dataDir) {
			return fmt.Errorf("不允许访问 Agent 数据目录内的文件")
		}
		resolvedDataDir, err := resolvePhysicalPath(dataDir)
		if err != nil {
			return fmt.Errorf("无法解析 Agent 数据目录路径: %w", err)
		}
		resolvedTarget, err := resolvePhysicalPath(clean)
		if err != nil {
			return err
		}
		if isPathWithinDir(resolvedTarget, resolvedDataDir) {
			return fmt.Errorf("不允许访问 Agent 数据目录内的文件")
		}
		if dataDirInfo, statErr := os.Stat(dataDir); statErr == nil {
			for cur := clean; ; {
				if info, err := os.Stat(cur); err == nil && os.SameFile(info, dataDirInfo) {
					return fmt.Errorf("不允许访问 Agent 数据目录内的文件")
				}
				parent := filepath.Dir(cur)
				if parent == cur {
					break
				}
				cur = parent
			}
		}
	}
	targetInfo, targetErr := os.Stat(raw)
	for _, protected := range m.protectedConfigPaths() {
		if strings.EqualFold(clean, filepath.Clean(protected)) {
			return fmt.Errorf("禁止将 Agent 配置文件作为 SQLite 数据库打开")
		}
		if targetErr == nil {
			if protInfo, err := os.Stat(protected); err == nil && os.SameFile(targetInfo, protInfo) {
				return fmt.Errorf("禁止将 Agent 配置文件作为 SQLite 数据库打开")
			}
		}
	}
	return nil
}

func encodeSQLiteURIPath(p string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(p) + 16)
	for i := 0; i < len(p); i++ {
		ch := p[i]
		if ch == '/' || (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' || ch == '~' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[ch>>4])
			b.WriteByte(hex[ch&0x0f])
		}
	}
	return b.String()
}

func buildSQLiteURI(rawPath string) string {
	const params = "?mode=rw&_txlock=immediate&_pragma=busy_timeout(5000)"
	if isWindowsDriveAbsPath(rawPath) {
		drive := rawPath[:2]
		rest := strings.ReplaceAll(rawPath[2:], "\\", "/")
		return "file:///" + drive + encodeSQLiteURIPath(rest) + params
	}
	return "file://" + encodeSQLiteURIPath(rawPath) + params
}

func sqliteFileURI(rawPath string) (string, error) {
	if err := validateSQLitePath(rawPath); err != nil {
		return "", err
	}
	return buildSQLiteURI(rawPath), nil
}

type sqliteTokenKind int

const (
	sqliteTokWord sqliteTokenKind = iota
	sqliteTokIdent
	sqliteTokSemi
	sqliteTokLParen
	sqliteTokOther
)

type sqliteToken struct {
	kind  sqliteTokenKind
	upper string
}

func tokenizeSQLite(script string) ([]sqliteToken, error) {
	var tokens []sqliteToken
	n := len(script)
	for i := 0; i < n; {
		ch := script[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f' || ch == '\v' {
			i++
			continue
		}
		if ch == '-' && i+1 < n && script[i+1] == '-' {
			i += 2
			for i < n && script[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && script[i+1] == '*' {
			end := strings.Index(script[i+2:], "*/")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		if (ch == 'x' || ch == 'X') && i+1 < n && script[i+1] == '\'' {
			i += 2
			closed := false
			for i < n {
				if script[i] == '\'' {
					i++
					if i < n && script[i] == '\'' {
						i++
						continue
					}
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("SQL 中的引号未闭合")
			}
			tokens = append(tokens, sqliteToken{kind: sqliteTokOther})
			continue
		}
		if ch == '\'' {
			i++
			closed := false
			for i < n {
				if script[i] == '\'' {
					i++
					if i < n && script[i] == '\'' {
						i++
						continue
					}
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("SQL 中的引号未闭合")
			}
			tokens = append(tokens, sqliteToken{kind: sqliteTokOther})
			continue
		}
		if ch == '"' || ch == '`' {
			quote := ch
			i++
			var ident strings.Builder
			closed := false
			for i < n {
				if script[i] == quote {
					i++
					if i < n && script[i] == quote {
						ident.WriteByte(quote)
						i++
						continue
					}
					closed = true
					break
				}
				ident.WriteByte(script[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("SQL 中的标识符引号未闭合")
			}
			tokens = append(tokens, sqliteToken{kind: sqliteTokIdent, upper: strings.ToUpper(ident.String())})
			continue
		}
		if ch == '[' {
			end := strings.IndexByte(script[i+1:], ']')
			if end < 0 {
				return nil, fmt.Errorf("SQL 中的方括号标识符未闭合")
			}
			tokens = append(tokens, sqliteToken{kind: sqliteTokIdent, upper: strings.ToUpper(script[i+1 : i+1+end])})
			i += 1 + end + 1
			continue
		}
		if ch == ';' {
			tokens = append(tokens, sqliteToken{kind: sqliteTokSemi})
			i++
			continue
		}
		if ch == '(' {
			tokens = append(tokens, sqliteToken{kind: sqliteTokLParen})
			i++
			continue
		}
		if ch >= '0' && ch <= '9' {
			i++
			for i < n && (sqlWordByte(script[i]) || script[i] == '.') {
				i++
			}
			tokens = append(tokens, sqliteToken{kind: sqliteTokOther})
			continue
		}
		if ch == '?' || ch == ':' || ch == '@' || ch == '$' {
			i++
			for i < n && sqlWordByte(script[i]) {
				i++
			}
			tokens = append(tokens, sqliteToken{kind: sqliteTokOther})
			continue
		}
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch == '_' || ch >= 0x80 {
			start := i
			i++
			for i < n && sqlWordByte(script[i]) {
				i++
			}
			tokens = append(tokens, sqliteToken{kind: sqliteTokWord, upper: strings.ToUpper(script[start:i])})
			continue
		}
		tokens = append(tokens, sqliteToken{kind: sqliteTokOther})
		i++
	}
	return tokens, nil
}

func validateSQLiteStatement(script string) error {
	tokens, err := tokenizeSQLite(script)
	if err != nil {
		return err
	}
	start := 0
	for i := 0; i <= len(tokens); i++ {
		if i < len(tokens) && tokens[i].kind != sqliteTokSemi {
			continue
		}
		seg := tokens[start:i]
		start = i + 1
		if len(seg) == 0 {
			continue
		}
		for k := range seg {
			if (seg[k].kind == sqliteTokWord || seg[k].kind == sqliteTokIdent) && seg[k].upper == "LOAD_EXTENSION" && k+1 < len(seg) && seg[k+1].kind == sqliteTokLParen {
				return fmt.Errorf("%s", errSQLiteForbiddenStmt)
			}
		}
		idx := 0
		if idx < len(seg) && seg[idx].kind == sqliteTokWord && seg[idx].upper == "EXPLAIN" {
			idx++
			if idx+1 < len(seg) && seg[idx].kind == sqliteTokWord && seg[idx].upper == "QUERY" && seg[idx+1].kind == sqliteTokWord && seg[idx+1].upper == "PLAN" {
				idx += 2
			}
		}
		if idx >= len(seg) || seg[idx].kind != sqliteTokWord {
			continue
		}
		switch seg[idx].upper {
		case "ATTACH", "DETACH":
			return fmt.Errorf("%s", errSQLiteForbiddenStmt)
		case "VACUUM":
			for j := idx + 1; j < len(seg); j++ {
				if (seg[j].kind == sqliteTokWord || seg[j].kind == sqliteTokIdent) && seg[j].upper == "INTO" {
					return fmt.Errorf("%s", errSQLiteForbiddenStmt)
				}
			}
		}
	}
	return nil
}

func checkSQLiteExistingFile(raw string) (os.FileInfo, error) {
	if err := validateSQLitePath(raw); err != nil {
		return nil, err
	}
	info, err := os.Stat(raw)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("SQLite 数据库文件不存在: %s", raw)
		}
		return nil, fmt.Errorf("无法访问 SQLite 数据库文件: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("SQLite 路径不是普通文件: %s", raw)
	}
	return info, nil
}

func sqlitePingHeaderOnly(c proto.DBConn) (map[string]any, error) {
	start := time.Now()
	info, err := checkSQLiteExistingFile(c.DBName)
	if err != nil {
		return map[string]any{"ok": false, "error": redactSQLDataError(c, err).Error()}, nil
	}
	if info.Size() > 0 {
		f, err := os.Open(c.DBName)
		if err != nil {
			return map[string]any{"ok": false, "error": redactSQLDataError(c, err).Error()}, nil
		}
		var header [16]byte
		n, readErr := io.ReadFull(f, header[:])
		_ = f.Close()
		if readErr != nil || n != 16 || string(header[:]) != "SQLite format 3\x00" {
			return map[string]any{"ok": false, "error": "文件不是有效的 SQLite 3 数据库"}, nil
		}
	}
	return map[string]any{
		"ok":         true,
		"latency_ms": time.Since(start).Milliseconds(),
		"version":    "SQLite 文件有效（32 位 Agent 暂不内置查询引擎）",
	}, nil
}

func sqliteColumnKind(dataType string) string {
	raw := strings.ToUpper(strings.TrimSpace(dataType))
	if strings.Contains(raw, "BLOB") {
		return "unsupported"
	}
	base := raw
	if i := strings.IndexByte(base, '('); i >= 0 {
		base = strings.TrimSpace(base[:i])
	}
	cleanBase := strings.TrimSpace(strings.TrimSuffix(base, "UNSIGNED"))
	switch cleanBase {
	case "BOOL", "BOOLEAN":
		return "boolean"
	case "DATE":
		return "date"
	case "DATETIME", "TIMESTAMP":
		return "datetime"
	case "TIME":
		return "time"
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "INTEGER", "BIGINT", "INT2", "INT8":
		return "integer"
	}
	if raw == "" || strings.Contains(raw, "CHAR") || strings.Contains(raw, "CLOB") || strings.Contains(raw, "TEXT") {
		return "text"
	}
	if strings.Contains(raw, "INT") {
		return "integer"
	}
	if strings.Contains(raw, "REAL") || strings.Contains(raw, "FLOA") || strings.Contains(raw, "DOUB") || strings.Contains(raw, "NUMERIC") || strings.Contains(raw, "DECIMAL") {
		return "number"
	}
	return "text"
}

func sqliteSelectExpr(name string) string {
	return fmt.Sprintf("CASE WHEN typeof(%s)='blob' THEN X'FF' ELSE SUBSTR(CAST(%s AS TEXT), 1, %d) END", name, name, sqlDataCellMax+1)
}

func loadSQLiteColumnsAndKeys(ctx context.Context, q sqlDataQuerier, schema *sqlDataSchema) error {
	rows, err := q.QueryContext(ctx, "PRAGMA table_xinfo("+sqlIdentifier("sqlite", schema.Table.Name)+")")
	if err != nil {
		return err
	}
	type pkEntry struct {
		order int
		name  string
		index int
	}
	var pks []pkEntry
	for rows.Next() {
		var cid, notnull, pk, hidden int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &notnull, &defaultValue, &pk, &hidden); err != nil {
			rows.Close()
			return err
		}
		if hidden == 1 {
			continue
		}
		if len(schema.Columns) >= sqlDataColumnMax {
			rows.Close()
			return fmt.Errorf("数据表超过 %d 列，暂不支持可视化浏览", sqlDataColumnMax)
		}
		kind := sqliteColumnKind(dataType)
		baseType := strings.ToLower(strings.TrimSpace(dataType))
		if i := strings.IndexByte(baseType, '('); i >= 0 {
			baseType = strings.TrimSpace(baseType[:i])
		}
		if kind == "integer" {
			baseType = "bigint"
		}
		generated := hidden == 2 || hidden == 3
		col := sqlDataColumn{
			Name:       name,
			DataType:   dataType,
			Nullable:   notnull == 0,
			PrimaryKey: pk > 0,
			Generated:  generated,
			HasDefault: defaultValue.Valid || generated,
			Writable:   !generated && kind != "unsupported",
			kind:       kind,
			baseType:   baseType,
		}
		if pk > 0 {
			pks = append(pks, pkEntry{order: pk, name: name, index: len(schema.Columns)})
		}
		schema.Columns = append(schema.Columns, col)
	}
	err = rows.Err()
	closeErr := rows.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if len(schema.Columns) == 0 {
		return fmt.Errorf("无法读取表字段")
	}
	sort.Slice(pks, func(i, j int) bool { return pks[i].order < pks[j].order })
	for _, entry := range pks {
		schema.PrimaryKey = append(schema.PrimaryKey, entry.name)
	}
	if len(pks) == 1 {
		idx := pks[0].index
		if strings.EqualFold(strings.TrimSpace(schema.Columns[idx].DataType), "INTEGER") {
			schema.Columns[idx].HasDefault = true
		}
	}
	return nil
}
