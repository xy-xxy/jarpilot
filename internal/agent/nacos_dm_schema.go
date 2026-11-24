package agent

import (
	"fmt"
	"regexp"
	"strings"
)

// The schema Nacos ships for MySQL always fits the installed version, so it is
// translated instead of keeping a copy for DM. Only the plain CREATE TABLE
// statements such a script consists of are understood; anything else is refused.

var (
	mysqlCreateTable = regexp.MustCompile("(?is)^CREATE\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?`?([A-Za-z0-9_]+)`?\\s*\\(")
	mysqlIndex       = regexp.MustCompile("(?is)^(UNIQUE\\s+)?(?:KEY|INDEX)\\s+`?([A-Za-z0-9_]+)`?\\s*\\((.*)\\)[^()]*$")
	mysqlPrimaryKey  = regexp.MustCompile(`(?is)^PRIMARY\s+KEY\s*\((.*)\)[^()]*$`)
	mysqlColumn      = regexp.MustCompile("(?is)^`?([A-Za-z0-9_]+)`?\\s+([A-Za-z]+)\\s*(?:\\(\\s*([0-9]+)\\s*(?:,\\s*([0-9]+)\\s*)?\\))?(.*)$")
	mysqlKeyColumn   = regexp.MustCompile("(?is)^`?([A-Za-z0-9_]+)`?(?:\\s*\\([0-9]+\\))?(?:\\s+(?:ASC|DESC))?$")
	mysqlDefault     = regexp.MustCompile(`(?is)\bDEFAULT\s+('(?:[^']|'')*'|[A-Za-z0-9_.+-]+(?:\([0-9]*\))?)`)
	mysqlComment     = regexp.MustCompile(`(?is)\bCOMMENT\s*(?:=\s*)?'(?:[^']|'')*'`)
	mysqlInsert      = regexp.MustCompile(`(?is)^INSERT\s+INTO\s`)
	mysqlDrop        = regexp.MustCompile("(?is)^DROP\\s+TABLE\\s+IF\\s+EXISTS\\s+[`A-Za-z0-9_]+$")
)

// closingParen returns the index of the parenthesis closing an already opened
// one, or -1.
func closingParen(text string) int {
	depth := 1
	var quote byte
	for i := 0; i < len(text); i++ {
		switch ch := text[i]; {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"' || ch == '`':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// splitTopLevel splits at commas outside parentheses and quotes.
func splitTopLevel(text string) []string {
	var parts []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(text); i++ {
		switch ch := text[i]; {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"' || ch == '`':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case ch == ',' && depth == 0:
			parts = append(parts, strings.TrimSpace(text[start:i]))
			start = i + 1
		}
	}
	return append(parts, strings.TrimSpace(text[start:]))
}

// Nacos names columns without quotes, which DM folds to upper case; quoting the
// upper-case name also keeps words DM reserves, such as USAGE, usable.
func dmName(name string) string { return `"` + strings.ToUpper(name) + `"` }

func dmKeyColumns(list string) (string, error) {
	var names []string
	for _, part := range splitTopLevel(list) {
		m := mysqlKeyColumn.FindStringSubmatch(part)
		if m == nil {
			return "", fmt.Errorf("无法识别索引字段 %s", part)
		}
		names = append(names, dmName(m[1]))
	}
	return strings.Join(names, ", "), nil
}

func dmColumnType(kind, size, scale string) (string, error) {
	switch strings.ToLower(kind) {
	case "bigint":
		return "BIGINT", nil
	case "int", "integer", "mediumint":
		return "INT", nil
	case "smallint":
		return "SMALLINT", nil
	case "tinyint", "boolean", "bool", "bit":
		return "TINYINT", nil
	case "varchar", "char":
		if size == "" {
			size = "1"
		}
		// MySQL counts characters; DM would count bytes.
		return strings.ToUpper(kind) + "(" + size + " CHAR)", nil
	case "text", "mediumtext", "longtext", "json":
		return "CLOB", nil
	case "blob", "mediumblob", "longblob":
		return "BLOB", nil
	case "datetime", "timestamp":
		if size == "" {
			size = "0"
		}
		return "TIMESTAMP(" + size + ")", nil
	case "date":
		return "DATE", nil
	case "double", "float":
		return "DOUBLE", nil
	case "decimal", "numeric":
		if size == "" {
			return "DECIMAL(10,0)", nil
		}
		if scale == "" {
			scale = "0"
		}
		return "DECIMAL(" + size + "," + scale + ")", nil
	}
	return "", fmt.Errorf("没有 %s 对应的达梦类型", kind)
}

func dmColumn(definition string) (column string, primary bool, err error) {
	definition = strings.TrimSpace(mysqlComment.ReplaceAllString(definition, ""))
	m := mysqlColumn.FindStringSubmatch(definition)
	if m == nil {
		return "", false, fmt.Errorf("无法识别字段 %s", definition)
	}
	name, kind, rest := m[1], m[2], m[5]
	if strings.EqualFold(name, "src_user") && strings.EqualFold(kind, "text") {
		// Compared with <> when migrating namespaces, which a CLOB does not allow.
		kind, m[3] = "varchar", "512"
	}
	dmType, err := dmColumnType(kind, m[3], m[4])
	if err != nil {
		return "", false, err
	}
	column = dmName(name) + " " + dmType
	upper := strings.ToUpper(rest)
	if strings.Contains(upper, "AUTO_INCREMENT") {
		column += " IDENTITY(1,1)"
	} else if d := mysqlDefault.FindStringSubmatch(rest); d != nil && !strings.EqualFold(d[1], "NULL") {
		value := d[1]
		if text := strings.Trim(value, "'"); strings.HasPrefix(value, "'") && !strings.Contains(dmType, "CHAR") && dmType != "CLOB" {
			value = text // numbers are quoted in the script
		}
		column += " DEFAULT " + value
	}
	if strings.Contains(upper, "NOT NULL") {
		column += " NOT NULL"
	}
	return column, strings.Contains(upper, "PRIMARY KEY"), nil
}

// nacosSchemaForDM translates Nacos' MySQL schema.
func nacosSchemaForDM(script []byte) (statements, tables []string, err error) {
	parts, err := splitSQLStatements("mysql", strings.TrimPrefix(string(script), "\xef\xbb\xbf"))
	if err != nil {
		return nil, nil, err
	}
	for _, part := range parts {
		statement := strings.TrimSpace(sqlLeadingNoise.ReplaceAllString(part, ""))
		if statement == "" || mysqlDrop.MatchString(statement) || nacosTransaction.MatchString(statement) {
			continue
		}
		if mysqlInsert.MatchString(statement) {
			statements = append(statements, strings.ReplaceAll(statement, "`", ""))
			continue
		}
		m := mysqlCreateTable.FindStringSubmatch(statement)
		body, end := "", -1
		if m != nil {
			body = statement[len(m[0]):]
			end = closingParen(body)
		}
		if end < 0 {
			return nil, nil, fmt.Errorf("脚本含有建表以外的语句（%s…）", strings.Fields(statement)[0])
		}
		table := strings.ToUpper(m[1])
		var columns, indexes []string
		for _, item := range splitTopLevel(body[:end]) {
			if key := mysqlPrimaryKey.FindStringSubmatch(item); key != nil {
				names, err := dmKeyColumns(key[1])
				if err != nil {
					return nil, nil, err
				}
				columns = append(columns, "PRIMARY KEY ("+names+")")
				continue
			}
			if index := mysqlIndex.FindStringSubmatch(item); index != nil {
				names, err := dmKeyColumns(index[3])
				if err != nil {
					return nil, nil, err
				}
				// MySQL scopes index names to the table, DM to the schema.
				unique := ""
				if index[1] != "" {
					unique = "UNIQUE "
				}
				indexes = append(indexes, "CREATE "+unique+"INDEX "+dmName(m[1]+"_"+index[2])+" ON "+dmName(table)+" ("+names+")")
				continue
			}
			column, primary, err := dmColumn(item)
			if err != nil {
				return nil, nil, fmt.Errorf("表 %s：%w", m[1], err)
			}
			if primary {
				column += " PRIMARY KEY"
			}
			columns = append(columns, column)
		}
		statements = append(statements, "CREATE TABLE "+dmName(table)+" (\n  "+strings.Join(columns, ",\n  ")+"\n)")
		statements = append(statements, indexes...)
		tables = append(tables, dmName(table))
	}
	if len(tables) == 0 {
		return nil, nil, fmt.Errorf("脚本里没有建表语句")
	}
	return statements, tables, nil
}
