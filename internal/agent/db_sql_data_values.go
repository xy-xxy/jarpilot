package agent

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	goora "github.com/sijms/go-ora/v2"

	"jarpilot/internal/proto"
)

var sqlNumericValue = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
var sqlIntegerValue = regexp.MustCompile(`^[+-]?[0-9]+$`)
var sqlTimeValue = regexp.MustCompile(`^-?[0-9]{1,3}:[0-5][0-9]:[0-5][0-9](?:\.[0-9]{1,6})?$`)
var sqlDecimalType = regexp.MustCompile(`(?i)^(?:decimal|numeric)\(([0-9]+),([0-9]+)\)`)

func sqlNormalizeNumber(value string) (normalized, digits string, exponent int, negative bool, err error) {
	if !sqlNumericValue.MatchString(value) {
		return "", "", 0, false, fmt.Errorf("无效数字")
	}
	value = strings.ToLower(strings.TrimPrefix(value, "+"))
	negative = strings.HasPrefix(value, "-")
	value = strings.TrimPrefix(value, "-")
	parts := strings.SplitN(value, "e", 2)
	if len(parts) == 2 {
		exponent, err = strconv.Atoi(parts[1])
		if err != nil || exponent < -1000 || exponent > 1000 {
			return "", "", 0, false, fmt.Errorf("数字指数过大")
		}
	}
	point := strings.IndexByte(parts[0], '.')
	if point < 0 {
		point = len(parts[0])
	}
	raw := strings.ReplaceAll(parts[0], ".", "")
	withoutLeading := strings.TrimLeft(raw, "0")
	if withoutLeading == "" {
		return "0", "0", 0, false, nil
	}
	exponent += point - (len(raw) - len(withoutLeading)) - 1
	digits = strings.TrimRight(withoutLeading, "0")
	normalized = digits[:1]
	if len(digits) > 1 {
		normalized += "." + digits[1:]
	}
	normalized += "e" + strconv.Itoa(exponent)
	if negative {
		normalized = "-" + normalized
	}
	return normalized, digits, exponent, negative, nil
}

func sqlColumnKind(dialect, dataType string) string {
	t := strings.ToLower(strings.TrimSpace(dataType))
	if dialect == "oracle" {
		switch t {
		case "number", "float", "integer", "decimal", "numeric":
			return "number"
		case "char", "varchar", "varchar2", "nchar", "nvarchar2":
			return "text"
		case "date":
			return "oracle_date"
		}
		if strings.HasPrefix(t, "timestamp") && !strings.Contains(t, "time zone") {
			return "oracle_timestamp"
		}
		return "unsupported"
	}
	switch dialect {
	case "postgresql":
		return postgresColumnKind(t)
	case "sqlserver":
		return sqlServerColumnKind(t)
	case "dm":
		return dmColumnKind(t)
	case "sqlite":
		return sqliteColumnKind(dataType)
	}
	switch t {
	case "tinyint", "smallint", "mediumint", "int", "integer", "bigint":
		return "integer"
	case "decimal", "numeric", "float", "double", "real":
		return "number"
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext", "enum", "set":
		return "text"
	case "json":
		return "json"
	case "date":
		return "date"
	case "datetime", "timestamp":
		return "datetime"
	case "time":
		return "time"
	case "year":
		return "year"
	}
	return "unsupported"
}

func sqlDataSelectColumns(dialect string, schema sqlDataSchema) string {
	var expressions []string
	for _, column := range schema.Columns {
		name := sqlIdentifier(dialect, column.Name)
		expr := "'[不支持类型，未读取]'"
		if dialect == "sqlserver" {
			expr = "N" + expr
		}
		if column.kind != "unsupported" {
			switch dialect {
			case "mysql", "mariadb":
				expr = fmt.Sprintf("LEFT(CAST(%s AS CHAR CHARACTER SET utf8mb4), %d)", name, sqlDataCellMax+1)
			case "postgresql":
				expr = postgresSelectExpr(name)
			case "sqlserver":
				expr = sqlServerSelectExpr(column, name)
			case "dm":
				expr = dmSelectExpr(column, name)
			case "sqlite":
				expr = sqliteSelectExpr(name)
			default:
				switch column.kind {
				case "number":
					expr = "TO_CHAR(" + name + ", 'TM9', 'NLS_NUMERIC_CHARACTERS = ''.,''')"
				case "oracle_date":
					expr = "TO_CHAR(" + name + ", 'YYYY-MM-DD HH24:MI:SS')"
				case "oracle_timestamp":
					expr = "TO_CHAR(" + name + ", 'YYYY-MM-DD HH24:MI:SS.FF9')"
				default:
					expr = fmt.Sprintf("SUBSTR(%s, 1, %d)", name, sqlDataCellMax+1)
				}
			}
		}
		expressions = append(expressions, expr+" AS "+name)
	}
	return strings.Join(expressions, ", ")
}

func cloneSQLValues(values map[string]*string) map[string]*string {
	copy := make(map[string]*string, len(values))
	for key, value := range values {
		if value == nil {
			copy[key] = nil
		} else {
			text := *value
			copy[key] = &text
		}
	}
	return copy
}

func equalSQLCell(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func scanSQLDataRow(rows *sql.Rows, schema sqlDataSchema, hasPageNumber bool) (sqlDataRow, error) {
	row := sqlDataRow{Values: map[string]*string{}, ReadOnlyReason: schema.ReadOnlyReason}
	values := make([]sql.NullString, len(schema.Columns))
	args := make([]any, len(values))
	for i := range values {
		args[i] = &values[i]
	}
	var pageNumber any
	if hasPageNumber {
		args = append(args, &pageNumber)
	}
	if err := rows.Scan(args...); err != nil {
		return row, err
	}
	for i, column := range schema.Columns {
		if column.kind == "unsupported" {
			row.ReadOnlyReason = "该行含二进制、LOB 或不支持的字段类型，仅支持浏览"
		}
		if !values[i].Valid {
			row.Values[column.Name] = nil
			if column.PrimaryKey {
				row.ReadOnlyReason = "主键值为空，无法安全定位该行"
			}
			continue
		}
		value := values[i].String
		if column.kind == "number" {
			value = plainSQLServerFloat(value)
		}
		if !utf8.ValidString(value) {
			value = strings.ToValidUTF8(value, "�")
			row.ReadOnlyReason = "该行含非 UTF-8 字节，仅支持浏览"
		}
		if utf8.RuneCountInString(value) > sqlDataCellMax {
			value = string([]rune(value)[:sqlDataCellMax]) + "…"
			row.ReadOnlyReason, row.Truncated = "字段值过长已截断，请使用数据库工具处理", true
		}
		row.Values[column.Name] = &value
	}
	return row, nil
}

func sqlDataBind(dialect string, column sqlDataColumn, input *string, position int) (any, string, error) {
	bind := sqlPlaceholder(dialect, position)
	if input == nil {
		if !column.Nullable {
			return nil, "", fmt.Errorf("字段 %q 不允许 NULL", column.Name)
		}
		return nil, bind, nil
	}
	value := *input
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > sqlDataCellMax {
		return nil, "", fmt.Errorf("字段 %q 的值无效或超过 %d 字符", column.Name, sqlDataCellMax)
	}
	bad := func() (any, string, error) {
		return nil, "", fmt.Errorf("字段 %q 的值不符合 %s 类型", column.Name, column.DataType)
	}
	if dialect == "sqlserver" && column.kind != "unsupported" {
		var err error
		if bind, err = sqlServerBind(column, bind); err != nil {
			return nil, "", err
		}
	}
	switch column.kind {
	case "unsupported":
		return nil, "", fmt.Errorf("字段 %q 的类型不支持写入", column.Name)
	case "boolean":
		switch strings.ToLower(value) {
		case "true", "t", "1":
			value = "1"
		case "false", "f", "0":
			value = "0"
		default:
			return bad()
		}
		if dialect == "postgresql" {
			value = map[string]string{"1": "true", "0": "false"}[value]
		}
	case "uuid":
		if !sqlUUIDValue.MatchString(value) {
			return bad()
		}
	case "text", "json":
		if column.maxChars > 0 && int64(utf8.RuneCountInString(value)) > column.maxChars {
			return bad()
		}
		if column.kind == "json" && !json.Valid([]byte(value)) {
			return bad()
		}
		if dialect == "oracle" && value == "" {
			if !column.Nullable {
				return nil, "", fmt.Errorf("Oracle 空字符串等同 NULL，字段 %q 不允许 NULL", column.Name)
			}
			return nil, bind, nil
		}
	case "integer":
		if !sqlIntegerValue.MatchString(value) {
			return bad()
		}
		number, ok := new(big.Int).SetString(value, 10)
		if !ok {
			return bad()
		}
		bits := map[string]uint{"byte": 8, "tinyint": 8, "smallint": 16, "mediumint": 24, "int": 32, "integer": 32, "bigint": 64}[column.baseType]
		if bits == 0 {
			return bad()
		}
		unsigned := dialect != "sqlite" && strings.Contains(strings.ToLower(column.DataType), "unsigned") || dialect == "sqlserver" && column.baseType == "tinyint"
		if unsigned {
			if number.Sign() < 0 || number.BitLen() > int(bits) {
				return bad()
			}
		} else {
			limit := new(big.Int).Lsh(big.NewInt(1), bits-1)
			if number.Cmp(new(big.Int).Neg(new(big.Int).Set(limit))) < 0 || number.Cmp(limit) >= 0 {
				return bad()
			}
		}
	case "number":
		normalized, digits, exponent, negative, err := sqlNormalizeNumber(value)
		if err != nil {
			return bad()
		}
		if dialect == "oracle" {
			if len(digits) > 38 || (digits != "0" && (exponent < -130 || exponent > 125)) {
				return bad()
			}
			number, err := goora.NewNumberFromString(normalized)
			if err != nil {
				return bad()
			}
			return number, bind, nil
		}
		if matches := sqlDecimalType.FindStringSubmatch(column.DataType); len(matches) == 3 && digits != "0" {
			precision, _ := strconv.Atoi(matches[1])
			scale, _ := strconv.Atoi(matches[2])
			if exponent+1 > precision-scale || len(digits)-1-exponent > scale {
				return bad()
			}
		}
		if negative && strings.Contains(strings.ToLower(column.DataType), "unsigned") {
			return bad()
		}
	case "date":
		if _, err := time.Parse("2006-01-02", value); err != nil {
			return bad()
		}
	case "datetime", "oracle_date", "oracle_timestamp":
		layout := "2006-01-02 15:04:05"
		parsed, err := time.Parse(layout, value)
		if err != nil && column.kind == "oracle_date" {
			parsed, err = time.Parse("2006-01-02", value)
		}
		if err != nil {
			return bad()
		}
		if dialect == "oracle" {
			if column.kind == "oracle_date" {
				if parsed.Nanosecond() != 0 {
					return bad()
				}
				return parsed.Format(layout), "TO_DATE(" + bind + ", 'YYYY-MM-DD HH24:MI:SS')", nil
			}
			return parsed.Format(layout + ".000000000"), "TO_TIMESTAMP(" + bind + ", 'YYYY-MM-DD HH24:MI:SS.FF9')", nil
		}
		if i := strings.IndexByte(value, '.'); i >= 0 && len(value)-i-1 > map[bool]int{true: 7, false: 6}[dialect == "sqlserver"] {
			return bad()
		}
	case "time":
		if !isMySQLFamily(dialect) {
			if !sqlClockValue.MatchString(value) {
				return bad()
			}
			break
		}
		if !sqlTimeValue.MatchString(value) {
			return bad()
		}
		hours, _ := strconv.Atoi(strings.SplitN(strings.TrimPrefix(value, "-"), ":", 2)[0])
		if hours > 838 {
			return bad()
		}
	case "year":
		if len(value) != 4 || !sqlIntegerValue.MatchString(value) {
			return bad()
		}
		year, _ := strconv.Atoi(value)
		if year != 0 && (year < 1901 || year > 2155) {
			return bad()
		}
	}
	return value, bind, nil
}

func sqlDataPrimaryWhere(dialect string, schema sqlDataSchema, values map[string]*string, offset int) (string, []any, error) {
	if len(schema.PrimaryKey) == 0 {
		return "", nil, fmt.Errorf("没有主键，不能定位单行")
	}
	columns := map[string]sqlDataColumn{}
	for _, column := range schema.Columns {
		columns[column.Name] = column
	}
	var where []string
	var args []any
	for _, key := range schema.PrimaryKey {
		column, ok := columns[key]
		value, exists := values[key]
		if !ok || !exists || value == nil {
			return "", nil, fmt.Errorf("主键快照不完整，请重新读取")
		}
		argument, bind, err := sqlDataBind(dialect, column, value, offset+len(args)+1)
		if err != nil {
			return "", nil, err
		}
		if argument == nil {
			return "", nil, fmt.Errorf("主键快照不能为 NULL")
		}
		where, args = append(where, sqlIdentifier(dialect, key)+"="+bind), append(args, argument)
	}
	return strings.Join(where, " AND "), args, nil
}

// PostgreSQL cannot order by json.
func sqlSortExpr(dialect string, column sqlDataColumn) string {
	name := sqlIdentifier(dialect, column.Name)
	if dialect == "postgresql" && column.kind == "json" {
		return "CAST(" + name + " AS text)"
	}
	return name
}

func sqlDataWhere(dialect string, schema sqlDataSchema, p proto.DBDataPayload) (string, []any, error) {
	var filters []proto.DBDataFilter
	if len(p.Filters) > 0 {
		if len(p.Filters) > 8 {
			return "", nil, fmt.Errorf("筛选条件最多 8 条")
		}
		if p.FilterColumn != "" || (p.FilterOp != "" && p.FilterOp != "eq") || p.FilterValue != "" {
			return "", nil, fmt.Errorf("请勿混用新版多条件筛选与旧版单字段筛选")
		}
		filters = p.Filters
	} else {
		if p.FilterColumn == "" {
			if (p.FilterOp != "" && p.FilterOp != "eq") || p.FilterValue != "" {
				return "", nil, fmt.Errorf("请先选择筛选字段")
			}
			return "", nil, nil
		}
		filters = []proto.DBDataFilter{{Column: p.FilterColumn, Op: p.FilterOp, Value: p.FilterValue}}
	}
	columns := map[string]sqlDataColumn{}
	for _, column := range schema.Columns {
		columns[column.Name] = column
	}
	var clauses []string
	var args []any
	for _, f := range filters {
		column, ok := columns[f.Column]
		if !ok || column.kind == "unsupported" {
			return "", nil, fmt.Errorf("筛选字段不存在或类型不支持")
		}
		name := sqlIdentifier(dialect, column.Name)
		op := f.Op
		if op == "" {
			op = "eq"
		}
		pos := len(args) + 1
		switch op {
		case "is_null":
			clauses = append(clauses, name+" IS NULL")
		case "not_null":
			clauses = append(clauses, name+" IS NOT NULL")
		case "eq", "ne":
			val := f.Value
			value, bind, err := sqlDataBind(dialect, column, &val, pos)
			if err != nil {
				return "", nil, err
			}
			if dialect == "postgresql" && column.kind == "json" { // json has no equality
				name, bind = "CAST("+name+" AS jsonb)", "CAST("+bind+" AS jsonb)"
			}
			if value == nil {
				return "", nil, fmt.Errorf("Oracle 空字符串等同 NULL，请使用为空或不为空筛选")
			}
			cmp := "="
			if op == "ne" {
				cmp = "<>"
			}
			clauses = append(clauses, name+cmp+bind)
			args = append(args, value)
		case "gt", "gte", "lt", "lte":
			if column.kind == "boolean" || column.kind == "json" {
				return "", nil, fmt.Errorf("范围比较不支持布尔或 JSON 字段")
			}
			val := f.Value
			value, bind, err := sqlDataBind(dialect, column, &val, pos)
			if err != nil {
				return "", nil, err
			}
			if value == nil {
				return "", nil, fmt.Errorf("Oracle 空字符串等同 NULL，不能用于范围比较")
			}
			cmp := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[op]
			clauses = append(clauses, name+cmp+bind)
			args = append(args, value)
		case "contains", "starts_with", "ends_with":
			if column.kind != "text" && column.kind != "json" {
				return "", nil, fmt.Errorf("模糊筛选仅支持文本或 JSON 字段")
			}
			if !utf8.ValidString(f.Value) || utf8.RuneCountInString(f.Value) > sqlDataCellMax {
				return "", nil, fmt.Errorf("筛选值过长或编码无效")
			}
			escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(f.Value)
			if dialect == "sqlserver" { // [ opens a character class
				escaped = strings.ReplaceAll(escaped, "[", "![")
			}
			if dialect == "postgresql" && column.kind == "json" {
				name = "CAST(" + name + " AS text)"
			}
			pattern := "%" + escaped + "%"
			if op == "starts_with" {
				pattern = escaped + "%"
			} else if op == "ends_with" {
				pattern = "%" + escaped
			}
			clauses = append(clauses, name+" LIKE "+sqlPlaceholder(dialect, pos)+" ESCAPE '!'")
			args = append(args, pattern)
		default:
			return "", nil, fmt.Errorf("不支持的筛选方式 %q", op)
		}
	}
	return " WHERE " + strings.Join(clauses, " AND "), args, nil
}

func sqlDataCountQuery(dialect string, schema sqlDataSchema, p proto.DBDataPayload) (string, []any, error) {
	where, args, err := sqlDataWhere(dialect, schema, p)
	if err != nil {
		return "", nil, err
	}
	return "SELECT COUNT(*) FROM " + sqlIdentifier(dialect, schema.Table.Name) + where, args, nil
}

func sqlDataRowsQuery(dialect string, schema sqlDataSchema, p proto.DBDataPayload, limit int) (string, []any, error) {
	columns := map[string]sqlDataColumn{}
	for _, column := range schema.Columns {
		columns[column.Name] = column
	}
	where, args, err := sqlDataWhere(dialect, schema, p)
	if err != nil {
		return "", nil, err
	}
	query := "SELECT " + sqlDataSelectColumns(dialect, schema) + " FROM " + sqlIdentifier(dialect, schema.Table.Name) + where
	var order []string
	used := map[string]bool{}
	if p.SortColumn != "" {
		column, ok := columns[p.SortColumn]
		if !ok || column.kind == "unsupported" {
			return "", nil, fmt.Errorf("排序字段不存在或类型不支持")
		}
		direction := " ASC"
		if p.SortDesc {
			direction = " DESC"
		}
		order, used[p.SortColumn] = append(order, sqlSortExpr(dialect, column)+direction), true
	}
	for _, key := range schema.PrimaryKey {
		column, exists := columns[key]
		if exists && column.kind != "unsupported" && !used[key] {
			order = append(order, sqlIdentifier(dialect, key)+" ASC")
			used[key] = true
		}
	}
	if len(order) == 0 {
		for _, column := range schema.Columns {
			if column.kind != "unsupported" {
				order = append(order, sqlSortExpr(dialect, column)+" ASC")
				break
			}
		}
	}
	if len(order) > 0 && dialect != "sqlserver" {
		query += " ORDER BY " + strings.Join(order, ", ")
	}
	switch dialect {
	case "mysql", "mariadb":
		return query + " LIMIT ? OFFSET ?", append(args, limit+1, p.Offset), nil
	case "postgresql", "sqlite", "dm":
		return fmt.Sprintf("%s LIMIT %d OFFSET %d", query, limit+1, p.Offset), args, nil
	}
	pageColumn := "JP_PAGE_0"
	for index := 0; ; index++ {
		collision := false
		for _, column := range schema.Columns {
			if strings.EqualFold(column.Name, pageColumn) {
				collision = true
				break
			}
		}
		if !collision {
			break
		}
		pageColumn = "JP_PAGE_" + strconv.Itoa(index+1)
	}
	pageAlias := sqlIdentifier(dialect, pageColumn)
	if dialect == "sqlserver" { // ROW_NUMBER instead of OFFSET, for releases before 2012
		if len(order) == 0 {
			order = append(order, "(SELECT 0)")
		}
		columnList := sqlDataSelectColumns(dialect, schema)
		query = strings.Replace(query, columnList, columnList+", ROW_NUMBER() OVER (ORDER BY "+strings.Join(order, ", ")+") AS "+pageAlias, 1)
		return fmt.Sprintf("SELECT * FROM (%s) jp_page WHERE %s > %d AND %s <= %d ORDER BY %s", query, pageAlias, p.Offset, pageAlias, p.Offset+limit+1, pageAlias), args, nil
	}
	upper, lower := sqlPlaceholder(dialect, len(args)+1), sqlPlaceholder(dialect, len(args)+2)
	query = "SELECT jp_page.* FROM (SELECT jp_source.*, ROWNUM AS " + pageAlias + " FROM (" + query + ") jp_source WHERE ROWNUM <= " + upper + ") jp_page WHERE jp_page." + pageAlias + " > " + lower + " ORDER BY jp_page." + pageAlias
	return query, append(args, p.Offset+limit+1, p.Offset), nil
}
