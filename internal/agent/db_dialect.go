package agent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/lib/pq"
	mssql "github.com/microsoft/go-mssqldb"

	"jarpilot/internal/proto"
)

// dbTypes are the connection types this Agent can open.
var dbTypes = []string{"redis", "mysql", "mariadb", "postgresql", "oracle", "sqlserver", "dm", "sqlite", "mongodb", "cache"}

func validDBType(t string) bool {
	for _, known := range dbTypes {
		if t == known {
			return true
		}
	}
	return false
}

func isMySQLFamily(t string) bool { return t == "mysql" || t == "mariadb" }

func isSQLType(t string) bool {
	switch t {
	case "mysql", "mariadb", "postgresql", "oracle", "sqlserver", "dm", "sqlite":
		return true
	}
	return false
}

// sqlDataSupported reports whether tables can be browsed and edited.
func sqlDataSupported(t string) bool { return isSQLType(t) }

func dbTypeLabel(t string) string {
	switch t {
	case "mysql":
		return "MySQL"
	case "mariadb":
		return "MariaDB"
	case "postgresql":
		return "PostgreSQL"
	case "oracle":
		return "Oracle"
	case "sqlserver":
		return "SQL Server"
	case "dm":
		return "达梦"
	case "sqlite":
		return "SQLite"
	case "mongodb":
		return "MongoDB"
	case "cache":
		return "InterSystems Caché"
	}
	return t
}

// An empty user would make the drivers fall back to the operating system
// account the Agent runs as (SSPI on Windows, the login name elsewhere).
func requireSQLUser(c proto.DBConn) error {
	if strings.TrimSpace(c.User) == "" {
		return fmt.Errorf("请填写 %s 用户名", dbTypeLabel(c.Type))
	}
	return nil
}

func postgresDSN(c proto.DBConn, sslmode string) string {
	name := c.DBName
	if name == "" {
		name = "postgres"
	}
	var dsn strings.Builder
	// The password is present even when empty, so that the driver never reads
	// the Agent account's own ~/.pgpass.
	for _, pair := range [][2]string{{"host", c.Host}, {"port", strconv.Itoa(c.Port)}, {"user", c.User}, {"password", c.Password}, {"dbname", name},
		{"sslmode", sslmode}, {"connect_timeout", "8"}, {"application_name", "JarPilot"}} {
		dsn.WriteString(pair[0] + "='" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(pair[1]) + "' ")
	}
	return dsn.String()
}

// postgresConnector behaves like libpq's sslmode=prefer, which lib/pq lacks.
type postgresConnector struct{ tls, plain *pq.Connector }

func newPostgresConnector(c proto.DBConn) (connector driver.Connector, err error) {
	if err := requireSQLUser(c); err != nil {
		return nil, err
	}
	// lib/pq panics on some PG* environment variables of the Agent.
	defer func() {
		if r := recover(); r != nil {
			connector, err = nil, fmt.Errorf("PostgreSQL 驱动初始化失败: %v", r)
		}
	}()
	tls, err := pq.NewConnector(postgresDSN(c, "require"))
	if err != nil {
		return nil, err
	}
	plain, err := pq.NewConnector(postgresDSN(c, "disable"))
	if err != nil {
		return nil, err
	}
	return &postgresConnector{tls: tls, plain: plain}, nil
}

func (c *postgresConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.tls.Connect(ctx)
	if err != nil && (errors.Is(err, pq.ErrSSLNotSupported) || strings.HasPrefix(err.Error(), "tls: ") || strings.Contains(err.Error(), "remote error: tls:")) {
		return c.plain.Connect(ctx)
	}
	return conn, err
}

func (c *postgresConnector) Driver() driver.Driver { return c.plain.Driver() }

// Only the login packet is encrypted unless the server asks for more, and TLS
// 1.0 is accepted because older SQL Server releases offer nothing newer.
func sqlServerDSN(c proto.DBConn) string {
	params := url.Values{
		"encrypt": {"false"}, "TrustServerCertificate": {"true"}, "tlsmin": {"1.0"},
		"dial timeout": {"8"}, "app name": {"JarPilot"},
	}
	if c.DBName != "" {
		params.Set("database", c.DBName)
	}
	u := &url.URL{Scheme: "sqlserver", Host: net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), User: url.UserPassword(c.User, c.Password), RawQuery: params.Encode()}
	return u.String()
}

func newSQLServerConnector(c proto.DBConn) (driver.Connector, error) {
	if err := requireSQLUser(c); err != nil {
		return nil, err
	}
	return mssql.NewConnector(sqlServerDSN(c))
}

// sqlCell renders one console value; kind is the driver's column type name.
func sqlCell(kind string, v any) string {
	data, ok := v.([]byte)
	if !ok {
		return cellToString(v)
	}
	if kind == "UNIQUEIDENTIFIER" && len(data) == 16 {
		var id mssql.UniqueIdentifier
		if id.Scan(data) == nil {
			return id.String()
		}
	}
	if !utf8.Valid(data) {
		const limit = 2048
		if len(data) > limit {
			return "0x" + hex.EncodeToString(data[:limit]) + "…"
		}
		return "0x" + hex.EncodeToString(data)
	}
	return string(data)
}

func sqlColumnTypeNames(dialect string, rows *sql.Rows, count int) []string {
	names := make([]string, count)
	if dialect != "sqlserver" {
		return names
	}
	if types, err := rows.ColumnTypes(); err == nil {
		for i := range types {
			if i < count {
				names[i] = types[i].DatabaseTypeName()
			}
		}
	}
	return names
}

const postgresColumnsQuery = `SELECT column_name, data_type,
 CASE WHEN data_type='numeric' AND numeric_precision IS NOT NULL THEN 'numeric('||numeric_precision||','||COALESCE(numeric_scale,0)||')'
      WHEN character_maximum_length IS NOT NULL THEN data_type||'('||character_maximum_length||')'
      WHEN data_type IN ('USER-DEFINED','ARRAY') THEN udt_name::text ELSE data_type::text END,
 is_nullable, column_default,
 CASE WHEN COALESCE(is_identity,'NO')='YES' OR column_default LIKE 'nextval(%' THEN 'auto_increment'
      WHEN COALESCE(is_generated,'NEVER')<>'NEVER' THEN 'STORED GENERATED' ELSE '' END,
 character_maximum_length
 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1 ORDER BY ordinal_position`

const sqlServerColumnsQuery = `SELECT c.COLUMN_NAME, c.DATA_TYPE,
 CASE WHEN c.DATA_TYPE IN ('decimal','numeric') THEN c.DATA_TYPE+'('+CAST(c.NUMERIC_PRECISION AS varchar(3))+','+CAST(c.NUMERIC_SCALE AS varchar(3))+')'
      WHEN c.DATA_TYPE IN ('char','varchar','nchar','nvarchar','binary','varbinary') THEN c.DATA_TYPE+'('+CASE WHEN c.CHARACTER_MAXIMUM_LENGTH=-1 THEN 'max' ELSE CAST(c.CHARACTER_MAXIMUM_LENGTH AS varchar(10)) END+')'
      WHEN c.DATA_TYPE IN ('time','datetime2','datetimeoffset') THEN c.DATA_TYPE+'('+CAST(c.DATETIME_PRECISION AS varchar(2))+')' ELSE c.DATA_TYPE END,
 c.IS_NULLABLE, c.COLUMN_DEFAULT,
 CASE WHEN COLUMNPROPERTY(OBJECT_ID(QUOTENAME(c.TABLE_SCHEMA)+'.'+QUOTENAME(c.TABLE_NAME)), c.COLUMN_NAME, 'IsIdentity')=1 THEN 'auto_increment'
      WHEN COLUMNPROPERTY(OBJECT_ID(QUOTENAME(c.TABLE_SCHEMA)+'.'+QUOTENAME(c.TABLE_NAME)), c.COLUMN_NAME, 'IsComputed')=1 THEN 'VIRTUAL GENERATED'
      WHEN c.DATA_TYPE='timestamp' THEN 'STORED GENERATED' ELSE '' END,
 CASE WHEN c.CHARACTER_MAXIMUM_LENGTH>0 THEN c.CHARACTER_MAXIMUM_LENGTH END
 FROM INFORMATION_SCHEMA.COLUMNS c WHERE c.TABLE_SCHEMA=SCHEMA_NAME() AND c.TABLE_NAME=@p1 ORDER BY c.ORDINAL_POSITION`

// %s is the current schema and the placeholder of the table name.
const standardPrimaryKeyQuery = `SELECT k.COLUMN_NAME FROM INFORMATION_SCHEMA.TABLE_CONSTRAINTS c
 JOIN INFORMATION_SCHEMA.KEY_COLUMN_USAGE k ON k.CONSTRAINT_SCHEMA=c.CONSTRAINT_SCHEMA AND k.CONSTRAINT_NAME=c.CONSTRAINT_NAME AND k.TABLE_NAME=c.TABLE_NAME
 WHERE c.TABLE_SCHEMA=%s AND c.TABLE_NAME=%s AND c.CONSTRAINT_TYPE='PRIMARY KEY' ORDER BY k.ORDINAL_POSITION`

const dmColumnsQuery = `SELECT COLUMN_NAME, DATA_TYPE,
 CASE WHEN DATA_TYPE IN ('DECIMAL','NUMERIC','DEC','NUMBER') AND DATA_PRECISION IS NOT NULL THEN DATA_TYPE||'('||DATA_PRECISION||','||COALESCE(DATA_SCALE,0)||')'
      WHEN DATA_TYPE IN ('CHAR','CHARACTER','VARCHAR','VARCHAR2','NCHAR','NVARCHAR','NVARCHAR2') AND CHAR_LENGTH>0 THEN DATA_TYPE||'('||CHAR_LENGTH||')'
      ELSE DATA_TYPE END,
 NULLABLE, DATA_DEFAULT,
 CASE WHEN COALESCE(VIRTUAL_COLUMN,'NO')='YES' THEN 'VIRTUAL GENERATED' ELSE '' END,
 CASE WHEN DATA_TYPE IN ('CHAR','CHARACTER','VARCHAR','VARCHAR2','NCHAR','NVARCHAR','NVARCHAR2') AND CHAR_LENGTH>0 THEN CHAR_LENGTH END
 FROM ALL_TAB_COLS WHERE OWNER=SYS_CONTEXT('USERENV','CURRENT_SCHEMA') AND TABLE_NAME=? AND COALESCE(HIDDEN_COLUMN,'NO')='NO' ORDER BY COLUMN_ID`

const dmIdentityColumnsQuery = `SELECT sc.NAME FROM SYS.SYSCOLUMNS sc JOIN SYS.SYSOBJECTS so ON so.ID=sc.ID JOIN SYS.SYSOBJECTS sch ON sch.ID=so.SCHID AND sch.TYPE$='SCH' WHERE sch.NAME=SYS_CONTEXT('USERENV','CURRENT_SCHEMA') AND so.NAME=? AND (sc.INFO2 & 1)=1`

func sqlColumnsQuery(dialect string) string {
	switch dialect {
	case "oracle":
		return "SELECT COLUMN_NAME, DATA_TYPE, NULLABLE, DATA_DEFAULT, VIRTUAL_COLUMN, CHAR_LENGTH FROM USER_TAB_COLS WHERE TABLE_NAME=:1 AND HIDDEN_COLUMN='NO' ORDER BY COLUMN_ID"
	case "dm":
		return dmColumnsQuery
	case "postgresql":
		return postgresColumnsQuery
	case "sqlserver":
		return sqlServerColumnsQuery
	}
	return "SELECT COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, EXTRA, CHARACTER_MAXIMUM_LENGTH FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? ORDER BY ORDINAL_POSITION"
}

func sqlPrimaryKeyQuery(dialect string) string {
	switch dialect {
	case "oracle":
		return "SELECT cc.COLUMN_NAME FROM USER_CONSTRAINTS c JOIN USER_CONS_COLUMNS cc ON cc.CONSTRAINT_NAME=c.CONSTRAINT_NAME AND cc.TABLE_NAME=c.TABLE_NAME WHERE c.TABLE_NAME=:1 AND c.CONSTRAINT_TYPE='P' AND c.STATUS='ENABLED' AND c.VALIDATED='VALIDATED' ORDER BY cc.POSITION"
	case "dm":
		return "SELECT cc.COLUMN_NAME FROM ALL_CONSTRAINTS c JOIN ALL_CONS_COLUMNS cc ON cc.OWNER=c.OWNER AND cc.CONSTRAINT_NAME=c.CONSTRAINT_NAME AND cc.TABLE_NAME=c.TABLE_NAME WHERE c.OWNER=SYS_CONTEXT('USERENV','CURRENT_SCHEMA') AND c.TABLE_NAME=? AND c.CONSTRAINT_TYPE='P' AND c.STATUS='ENABLED' ORDER BY cc.POSITION"
	case "postgresql":
		return fmt.Sprintf(standardPrimaryKeyQuery, "current_schema()", "$1")
	case "sqlserver":
		return fmt.Sprintf(standardPrimaryKeyQuery, "SCHEMA_NAME()", "@p1")
	}
	return "SELECT COLUMN_NAME FROM INFORMATION_SCHEMA.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? AND CONSTRAINT_NAME='PRIMARY' ORDER BY ORDINAL_POSITION"
}

func postgresColumnKind(t string) string {
	switch t {
	case "smallint", "integer", "bigint":
		return "integer"
	case "numeric", "real", "double precision":
		return "number"
	case "character varying", "character", "text":
		return "text"
	case "json", "jsonb":
		return "json"
	case "boolean":
		return "boolean"
	case "uuid":
		return "uuid"
	case "date":
		return "date"
	case "timestamp without time zone":
		return "datetime"
	case "time without time zone":
		return "time"
	}
	return "unsupported"
}

func sqlServerColumnKind(t string) string {
	switch t {
	case "tinyint", "smallint", "int", "bigint":
		return "integer"
	case "decimal", "numeric", "float", "real", "money", "smallmoney":
		return "number"
	case "char", "varchar", "nchar", "nvarchar":
		return "text"
	case "bit":
		return "boolean"
	case "uniqueidentifier":
		return "uuid"
	case "date":
		return "date"
	case "datetime", "datetime2", "smalldatetime":
		return "datetime"
	case "time":
		return "time"
	}
	return "unsupported"
}

func postgresSelectExpr(name string) string {
	return fmt.Sprintf("LEFT(CAST(%s AS text), %d)", name, sqlDataCellMax+1)
}

func sqlServerSelectExpr(column sqlDataColumn, name string) string {
	switch column.kind {
	case "text":
		return fmt.Sprintf("LEFT(CAST(%s AS nvarchar(max)), %d)", name, sqlDataCellMax+1)
	case "date":
		return "CONVERT(nvarchar(10), " + name + ", 23)"
	case "datetime", "time":
		return "CONVERT(nvarchar(40), " + name + ", 121)"
	case "number":
		// Style 2 is lossless for money and keeps 16 digits for float.
		return "CONVERT(nvarchar(64), " + name + ", 2)"
	}
	return "CONVERT(nvarchar(64), " + name + ")"
}

func dmColumnKind(t string) string {
	if strings.Contains(t, "time zone") {
		return "unsupported"
	}
	base := t
	if i := strings.IndexByte(base, '('); i >= 0 {
		base = strings.TrimSpace(base[:i])
	}
	switch base {
	case "tinyint", "byte", "smallint", "int", "integer", "bigint":
		return "integer"
	case "number", "decimal", "numeric", "dec", "float", "double", "double precision", "real":
		return "number"
	case "bit":
		return "boolean"
	case "char", "character", "varchar", "varchar2", "nchar", "nvarchar", "nvarchar2":
		return "text"
	case "date":
		return "date"
	case "time":
		return "time"
	case "datetime", "timestamp":
		return "datetime"
	}
	return "unsupported"
}

func dmSelectExpr(column sqlDataColumn, name string) string {
	switch column.kind {
	case "integer", "number", "boolean":
		return "CAST(" + name + " AS VARCHAR(128))"
	case "date":
		return "TO_CHAR(" + name + ", 'YYYY-MM-DD')"
	case "time":
		return "TO_CHAR(" + name + ", 'HH24:MI:SS')"
	case "datetime":
		return "RTRIM(RTRIM(TO_CHAR(" + name + ", 'YYYY-MM-DD HH24:MI:SS.FF6'), '0'), '.')"
	}
	return fmt.Sprintf("SUBSTR(%s, 1, %d)", name, sqlDataCellMax+1)
}

var sqlServerFloat = regexp.MustCompile(`^-?[0-9]\.[0-9]+e[+-][0-9]{3}$`)

// plainSQLServerFloat turns 1.000000000000000e-001 into 0.1.
func plainSQLServerFloat(value string) string {
	if !sqlServerFloat.MatchString(value) {
		return value
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return value
	}
	if size := math.Abs(number); size != 0 && (size < 1e-6 || size >= 1e21) {
		return strconv.FormatFloat(number, 'g', -1, 64)
	}
	return strconv.FormatFloat(number, 'f', -1, 64)
}

var (
	sqlServerTypeName = regexp.MustCompile(`^[a-z0-9]+(\([0-9]+(,[0-9]+)?\))?$`)
	sqlUUIDValue      = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)
	sqlClockValue     = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:\.[0-9]{1,7})?$`)
	sqlCollationName  = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)
)

// Parameters arrive as nvarchar; SQL Server refuses or reinterprets several
// implicit conversions (money, dates under another language), so name the type.
func sqlServerBind(column sqlDataColumn, bind string) (string, error) {
	if column.kind == "text" {
		return bind, nil
	}
	kind := strings.ToLower(column.DataType)
	if !sqlServerTypeName.MatchString(kind) {
		return "", fmt.Errorf("字段 %q 的类型不支持写入", column.Name)
	}
	switch column.kind {
	case "datetime", "time":
		return "CONVERT(" + kind + ", " + bind + ", 121)", nil
	case "date":
		return "CONVERT(date, " + bind + ", 23)", nil
	}
	return "CONVERT(" + kind + ", " + bind + ")", nil
}

// checkSQLServerText refuses characters a char/varchar column cannot store:
// SQL Server would silently turn them into question marks.
func checkSQLServerText(ctx context.Context, q sqlDataQuerier, schema sqlDataSchema, values map[string]*string) error {
	for _, column := range schema.Columns {
		value := values[column.Name]
		if value == nil || column.baseType != "char" && column.baseType != "varchar" || strings.IndexFunc(*value, func(r rune) bool { return r > 126 }) < 0 {
			continue
		}
		collation, err := sqlServerScalar(ctx, q, "SELECT COLLATION_NAME FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA=SCHEMA_NAME() AND TABLE_NAME=@p1 AND COLUMN_NAME=@p2", schema.Table.Name, column.Name)
		if err != nil {
			return err
		}
		if !sqlCollationName.MatchString(collation) {
			return fmt.Errorf("无法确认字段 %q 的排序规则，请改用 SQL 控制台", column.Name)
		}
		same, err := sqlServerScalar(ctx, q, "SELECT CASE WHEN CONVERT(nvarchar(max), CONVERT(varchar(max), @p1 COLLATE "+collation+")) COLLATE Latin1_General_BIN2 = CONVERT(nvarchar(max), @p1) COLLATE Latin1_General_BIN2 THEN '1' ELSE '0' END", *value)
		if err != nil {
			return err
		}
		if same != "1" {
			return fmt.Errorf("字段 %q 是 %s，其字符集存不下填写的部分字符，已取消", column.Name, column.baseType)
		}
	}
	return nil
}

func sqlServerScalar(ctx context.Context, q sqlDataQuerier, query string, args ...any) (string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var value sql.NullString
	if rows.Next() {
		if err := rows.Scan(&value); err != nil {
			return "", err
		}
	}
	return value.String, rows.Err()
}
