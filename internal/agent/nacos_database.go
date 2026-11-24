package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"

	"jarpilot/internal/proto"
)

// nacosPlatform is what Nacos needs to reach one type of database. Nacos only
// knows MySQL and its embedded database by itself; the others need a datasource
// plugin and a JDBC driver in the plugins directory.
type nacosPlatform struct {
	prefix    string // of the JDBC URL
	params    string // default tail of the JDBC URL
	driver    string // class name
	testQuery string // when SELECT 1 is not valid SQL
	packages  []string
	nested    []string // file name parts of bundled plugin JARs
	driverJar []string // file name parts of bundled drivers
	pluginTip string
	driverTip string
	scripts   []string
}

var nacosPlatforms = map[string]nacosPlatform{
	"mysql": {
		prefix: "jdbc:mysql:", params: "?characterEncoding=utf8&connectTimeout=1000&socketTimeout=3000&autoReconnect=true&useUnicode=true&useSSL=false&allowPublicKeyRetrieval=true&serverTimezone=UTC",
		driver: "com.mysql.cj.jdbc.Driver", scripts: []string{"mysql-schema.sql", "nacos-mysql.sql"},
	},
	"postgresql": {
		prefix: "jdbc:postgresql:", params: "?tcpKeepAlive=true&reWriteBatchedInserts=true&ApplicationName=nacos_java",
		driver: "org.postgresql.Driver", packages: []string{"postgresql", "postgres"}, nested: []string{"datasource-plugin-postgresql", "postgresql-datasource-plugin"}, driverJar: []string{"postgresql-"},
		pluginTip: "nacos-datasource-plugin-postgresql", driverTip: "postgresql-*.jar", scripts: []string{"pg-schema.sql", "postgresql-schema.sql", "nacos-pg.sql", "nacos-postgresql.sql"},
	},
	"oracle": {
		prefix: "jdbc:oracle:", driver: "oracle.jdbc.OracleDriver", testQuery: "SELECT 1 FROM dual",
		packages: []string{"oracle"}, nested: []string{"datasource-plugin-oracle", "oracle-datasource-plugin"}, driverJar: []string{"ojdbc"},
		pluginTip: "nacos-datasource-plugin-oracle", driverTip: "ojdbc8.jar 或更新", scripts: []string{"oracle-schema.sql", "nacos-oracle.sql"},
	},
	"sqlserver": {
		prefix: "jdbc:sqlserver:", params: ";encrypt=false;trustServerCertificate=true", driver: "com.microsoft.sqlserver.jdbc.SQLServerDriver",
		packages: []string{"mssql", "sqlserver"}, nested: []string{"datasource-plugin-mssql", "datasource-plugin-sqlserver", "mssql-datasource-plugin", "sqlserver-datasource-plugin"}, driverJar: []string{"mssql-jdbc"},
		pluginTip: "nacos-mssql-datasource-plugin-ext", driverTip: "mssql-jdbc-*.jar", scripts: []string{"mssql-schema.sql", "sqlserver-schema.sql", "nacos-mssql.sql"},
	},
	"dm": {
		prefix: "jdbc:dm:", params: "?compatibleMode=mysql&ignoreCase=true&ENCODING=utf-8", driver: "dm.jdbc.driver.DmDriver",
		packages: []string{"dm", "dameng"}, nested: []string{"datasource-plugin-dm", "dm-datasource-plugin"}, driverJar: []string{"dmjdbcdriver"},
		pluginTip: "nacos-dm-datasource-plugin-ext", driverTip: "DmJdbcDriver18.jar", scripts: []string{"dm-schema.sql", "nacos-dm.sql"},
	},
}

var (
	nacosHostRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
	nacosDBNameRe = regexp.MustCompile(`^[A-Za-z0-9_$.-]{1,128}$`)
	nacosURLForms = map[string]*regexp.Regexp{
		"mysql":      regexp.MustCompile(`^jdbc:mysql://(\[[0-9A-Fa-f:.]+\]|[^/:,?()]+)(?::([0-9]+))?/([^?/]*)(\?.*)?$`),
		"postgresql": regexp.MustCompile(`^jdbc:postgresql://(\[[0-9A-Fa-f:.]+\]|[^/:,?()]+)(?::([0-9]+))?/([^?/]*)(\?.*)?$`),
		"oracle":     regexp.MustCompile(`^jdbc:oracle:thin:@//(\[[0-9A-Fa-f:.]+\]|[^/:,?()]+)(?::([0-9]+))?/([^?/]*)(\?.*)?$`),
		"dm":         regexp.MustCompile(`^jdbc:dm://(\[[0-9A-Fa-f:.]+\]|[^/:,?()]+)(?::([0-9]+))?(?:/([^?/]*))?(\?.*)?$`),
		"sqlserver":  regexp.MustCompile(`^jdbc:sqlserver://(\[[0-9A-Fa-f:.]+\]|[^/:,;\\]+)(?::([0-9]+))?()(;.*)?$`),
	}
	nacosDefaultPorts = map[string]int{"mysql": 3306, "postgresql": 5432, "oracle": 1521, "sqlserver": 1433, "dm": 5236}
	nacosDatabaseMu   sync.Mutex
)

func nacosText(value string) bool {
	// Spring would expand ${...} and drop surrounding spaces.
	return len(value) <= 128 && strings.IndexFunc(value, unicode.IsControl) < 0 && !strings.Contains(value, "${") && strings.TrimSpace(value) == value
}

func validateNacosDatabase(db proto.NacosDatabase) error {
	if db.Type == "" {
		return nil
	}
	platform, ok := nacosPlatforms[db.Type]
	if !ok {
		return fmt.Errorf("不支持的数据库类型 %q", db.Type)
	}
	if db.URL != "" {
		if len(db.URL) > 2048 || !strings.HasPrefix(db.URL, platform.prefix) || strings.Contains(db.URL, "${") || strings.TrimSpace(db.URL) != db.URL || strings.IndexFunc(db.URL, unicode.IsControl) >= 0 {
			return fmt.Errorf("JDBC 地址无效，应以 %s 开头", platform.prefix)
		}
	} else {
		if net.ParseIP(db.Host) == nil && !nacosHostRe.MatchString(db.Host) {
			return fmt.Errorf("数据库地址无效")
		}
		if db.Port < 1 || db.Port > 65535 {
			return fmt.Errorf("数据库端口必须是 1–65535")
		}
		if !nacosDBNameRe.MatchString(db.Name) && !(db.Type == "dm" && db.Name == "") {
			return fmt.Errorf("%s只允许字母、数字、下划线、横线、点和 $", map[string]string{"oracle": "服务名", "dm": "模式名"}[db.Type]+map[bool]string{true: "数据库名"}[db.Type != "oracle" && db.Type != "dm"])
		}
	}
	if db.User == "" {
		return fmt.Errorf("请填写数据库账号")
	}
	if !nacosText(db.User) || !nacosText(db.Password) {
		return fmt.Errorf("数据库账号或密码含有不支持的字符")
	}
	return nil
}

// nacosJDBCURL builds the URL; tail holds its parameters.
func nacosJDBCURL(db proto.NacosDatabase, tail string) string {
	if db.URL != "" {
		return db.URL
	}
	address := net.JoinHostPort(db.Host, strconv.Itoa(db.Port))
	switch db.Type {
	case "oracle":
		return "jdbc:oracle:thin:@//" + address + "/" + db.Name + tail
	case "sqlserver":
		return "jdbc:sqlserver://" + address + ";databaseName=" + db.Name + tail
	case "dm":
		if db.Name != "" {
			tail = "?schema=" + db.Name + "&" + strings.TrimPrefix(tail, "?")
		}
		return "jdbc:dm://" + address + strings.TrimSuffix(tail, "&")
	}
	return nacosPlatforms[db.Type].prefix + "//" + address + "/" + db.Name + tail
}

// parseNacosJDBCURL reads back the parts of a URL, and the rest as tail. Other
// forms (several hosts, Oracle SIDs or descriptors) are shown as a whole.
func parseNacosJDBCURL(kind, raw string) (db proto.NacosDatabase, tail string, ok bool) {
	form := nacosURLForms[kind]
	if form == nil {
		return db, "", false
	}
	m := form.FindStringSubmatch(raw)
	if m == nil {
		return db, "", false
	}
	db = proto.NacosDatabase{Type: kind, Host: strings.Trim(m[1], "[]"), Port: nacosDefaultPorts[kind], Name: m[3]}
	if m[2] != "" {
		db.Port, _ = strconv.Atoi(m[2])
	}
	tail = m[4]
	switch kind {
	case "sqlserver":
		var rest []string
		for _, pair := range strings.Split(strings.Trim(tail, ";"), ";") {
			key, value, _ := strings.Cut(pair, "=")
			if key = strings.ToLower(strings.TrimSpace(key)); key == "databasename" || key == "database" {
				db.Name = value
			} else if pair != "" {
				rest = append(rest, pair)
			}
		}
		if tail = ""; len(rest) > 0 {
			tail = ";" + strings.Join(rest, ";")
		}
	case "dm":
		var rest []string
		for _, pair := range strings.Split(strings.TrimPrefix(tail, "?"), "&") {
			if key, value, _ := strings.Cut(pair, "="); strings.EqualFold(key, "schema") {
				db.Name = value
			} else if pair != "" {
				rest = append(rest, pair)
			}
		}
		if tail = ""; len(rest) > 0 {
			tail = "?" + strings.Join(rest, "&")
		}
	}
	return db, tail, validateNacosDatabase(proto.NacosDatabase{Type: kind, Host: db.Host, Port: db.Port, Name: db.Name, User: "x"}) == nil
}

// ---- application.properties ----

// nacosPropertyKey folds the two spellings of an indexed key: db.url[0], db.url.0.
func nacosPropertyKey(line string) (key, value string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || trimmed[0] == '#' || trimmed[0] == '!' {
		return "", "", false
	}
	key, value, ok = strings.Cut(trimmed, "=")
	key = strings.NewReplacer("[", ".", "]", "").Replace(strings.TrimSpace(key))
	return key, strings.TrimSpace(value), ok
}

func nacosProperties(text string) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if key, value, ok := nacosPropertyKey(line); ok {
			values[key] = unescapeProperty(value)
		}
	}
	return values
}

func unescapeProperty(value string) string {
	if !strings.Contains(value, `\`) {
		return value
	}
	var out []uint16
	runes := []rune(value)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\\' && i+1 < len(runes) {
			i++
			r = runes[i]
			switch r {
			case 't':
				r = '\t'
			case 'n':
				r = '\n'
			case 'r':
				r = '\r'
			case 'f':
				r = '\f'
			case 'u':
				if i+4 < len(runes) {
					if code, err := strconv.ParseUint(string(runes[i+1:i+5]), 16, 16); err == nil {
						out = append(out, uint16(code))
						i += 4
						continue
					}
				}
			}
		}
		out = append(out, utf16.Encode([]rune{r})...)
	}
	return string(utf16.Decode(out))
}

// updateNacosProperties replaces or appends keys. Dropped keys are commented
// out, except secrets, which are deleted.
func updateNacosProperties(text string, set map[string]string, drop map[string]bool) (string, error) {
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimRight(text, "\r\n"), "\r\n", "\n"), "\n")
	var out []string
	done := map[string]bool{}
	for _, line := range lines {
		key, value, ok := nacosPropertyKey(line)
		replacement, replace := set[key]
		if !ok || !replace && !drop[key] {
			out = append(out, line)
			continue
		}
		if (len(value)-len(strings.TrimRight(value, `\`)))%2 == 1 {
			return "", fmt.Errorf("application.properties 的 %s 使用了续行，请直接编辑文件", key)
		}
		switch {
		case replace && !done[key]:
			out = append(out, key+"="+escapeProperty(replacement))
			done[key] = true
		case drop[key] && !strings.Contains(key, "password"):
			out = append(out, "# "+strings.TrimSpace(line))
		}
	}
	var missing []string
	for key, value := range set {
		if !done[key] {
			missing = append(missing, key+"="+escapeProperty(value))
		}
	}
	sort.Strings(missing)
	return strings.Join(append(out, missing...), newline) + newline, nil
}

func nacosRevision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func nacosStored(values map[string]string, key string) string {
	if value := values[key+".0"]; value != "" {
		return value
	}
	return values[key]
}

// nacosDatabaseInfo describes the configured datasource without its password.
func nacosDatabaseInfo(data []byte, mode string) (info proto.NacosDatabaseInfo, tail, password string) {
	values := nacosProperties(string(data))
	info.Revision, info.Mode = nacosRevision(data), mode
	platform := values["spring.sql.init.platform"]
	if platform == "" {
		platform = values["spring.datasource.platform"]
	}
	count, _ := strconv.Atoi(values["db.num"])
	if platform == "" || platform == "derby" {
		if count == 0 || platform == "derby" || mode != "cluster" {
			return info, "", ""
		}
		platform = "mysql" // a cluster without a platform uses MySQL
	}
	password = nacosStored(values, "db.password")
	info.PasswordSet = password != ""
	raw := values["db.url.0"]
	db, tail, ok := parseNacosJDBCURL(platform, raw)
	if !ok {
		db = proto.NacosDatabase{Type: platform, URL: raw}
	}
	db.User = nacosStored(values, "db.user")
	info.DB = db
	switch {
	case nacosPlatforms[platform].driver == "":
		info.ReadOnly = fmt.Sprintf("当前数据库类型是 %s，请在 application.properties 里修改", platform)
	case count > 1:
		info.ReadOnly = "配置了多个数据库地址（db.num 大于 1），请在 application.properties 里修改"
	}
	return info, tail, password
}

// writeNacosDatabase updates the datasource in place, so that the file keeps
// its owner and mode.
func writeNacosDatabase(file string, db proto.NacosDatabase, major int) ([]byte, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	info, tail, password := nacosDatabaseInfo(data, "cluster")
	values := nacosProperties(string(data))
	set := map[string]string{}
	drop := map[string]bool{"db.user": true, "db.password": true}
	if db.Type == "" {
		for _, key := range []string{"spring.sql.init.platform", "spring.datasource.platform", "db.num", "db.url.0", "db.user.0", "db.password.0", "db.pool.config.driverClassName", "db.pool.config.connectionTestQuery"} {
			drop[key] = true
		}
	} else {
		if db.KeepPassword {
			db.Password = password
		}
		platform := nacosPlatforms[db.Type]
		jdbc := nacosJDBCURL(db, platform.params)
		if old := info.DB; old.Type == db.Type && old.Host != "" && db.URL == "" {
			jdbc = nacosJDBCURL(db, tail)
			if old.Host == db.Host && old.Port == db.Port && old.Name == db.Name {
				jdbc = values["db.url.0"]
			}
		}
		// Indexed keys: Spring splits a plain db.password at commas.
		set["spring.sql.init.platform"], set["db.num"], set["db.url.0"] = db.Type, "1", jdbc
		set["db.user.0"], set["db.password.0"] = db.User, db.Password
		if major == 2 || values["spring.datasource.platform"] != "" {
			set["spring.datasource.platform"] = db.Type // read by releases before 2.2
		}
		if info.DB.Type != db.Type {
			if db.Type == "mysql" { // the default of every release
				drop["db.pool.config.driverClassName"] = true
			} else {
				set["db.pool.config.driverClassName"] = platform.driver
			}
			if platform.testQuery == "" {
				drop["db.pool.config.connectionTestQuery"] = true
			} else {
				set["db.pool.config.connectionTestQuery"] = platform.testQuery
			}
		}
	}
	text, err := updateNacosProperties(string(data), set, drop)
	if err != nil {
		return nil, err
	}
	return []byte(text), os.WriteFile(file, []byte(text), 0o600)
}

// ---- plugins and drivers ----

const nacosJarScanLimit = 300

// nacosMissingJars names the parts Nacos lacks to use a database. The check is
// by class and file name, so it can only advise.
func nacosMissingJars(home, kind string) []string {
	platform := nacosPlatforms[kind]
	if len(platform.packages) == 0 {
		return nil
	}
	plugin, driver, pluggable := false, false, false
	contains := func(name string, parts []string) bool {
		for _, part := range parts {
			if strings.Contains(name, part) {
				return true
			}
		}
		return false
	}
	if archive, err := zip.OpenReader(filepath.Join(home, "target", "nacos-server.jar")); err == nil {
		for _, entry := range archive.File {
			name := strings.ToLower(path.Base(entry.Name))
			if !strings.HasSuffix(name, ".jar") {
				continue
			}
			pluggable = pluggable || strings.HasPrefix(name, "nacos-datasource-plugin")
			plugin = plugin || contains(name, platform.nested)
			driver = driver || contains(name, platform.driverJar)
		}
		archive.Close()
	}
	driverEntry := strings.ReplaceAll(platform.driver, ".", "/") + ".class"
	jars, _ := filepath.Glob(filepath.Join(home, "plugins", "*.jar"))
	for i, jar := range jars {
		if i >= nacosJarScanLimit || driver {
			break
		}
		archive, err := zip.OpenReader(jar)
		if err != nil {
			continue
		}
		for _, entry := range archive.File {
			driver = driver || entry.Name == driverEntry
		}
		archive.Close()
	}
	plugin = plugin || nacosHasPlugin(home, kind, "")
	if kind == "dm" && !plugin { // installed together with the settings
		plugin = len(nacosMySQLSource(home).mappers) > 0
	}
	var missing []string
	if !plugin {
		tip := "数据源插件（" + platform.pluginTip + "）"
		if !pluggable && len(jars) == 0 {
			tip = "数据源插件（该 Nacos 版本可能不支持 MySQL 以外的数据库，需 2.2 或更新）"
		}
		missing = append(missing, tip)
	}
	if !driver {
		missing = append(missing, "JDBC 驱动（"+platform.driverTip+"）")
	}
	return missing
}

// nacosHasPlugin looks for the mappers of a database in plugins/*.jar.
func nacosHasPlugin(home, kind, except string) bool {
	jars, _ := filepath.Glob(filepath.Join(home, "plugins", "*.jar"))
	for i, jar := range jars {
		if i >= nacosJarScanLimit {
			break
		}
		if except != "" && filepath.Base(jar) == except {
			continue
		}
		archive, err := zip.OpenReader(jar)
		if err != nil {
			continue
		}
		found := false
		for _, entry := range archive.File {
			rest := strings.TrimPrefix(entry.Name, "com/alibaba/nacos/plugin/datasource/impl/")
			if rest == entry.Name || !strings.HasSuffix(rest, ".class") {
				continue
			}
			for _, name := range nacosPlatforms[kind].packages {
				found = found || strings.SplitN(rest, "/", 2)[0] == name
			}
		}
		archive.Close()
		if found {
			return true
		}
	}
	return false
}

const nacosTranslated = "（转换为达梦语法）"

// nacosSchemaScript finds the script that creates the tables, in conf/ or in a
// plugin JAR.
func nacosSchemaScript(home, kind string) (name string, content []byte) {
	platform := nacosPlatforms[kind]
	if kind == "dm" { // the MySQL script always fits the installed version
		if name, content := nacosSchemaScript(home, "mysql"); name != "" {
			return name + nacosTranslated, content
		}
	}
	for _, script := range platform.scripts {
		file := filepath.Join(home, "conf", script)
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() && info.Size() <= 1<<20 {
			if data, err := os.ReadFile(file); err == nil {
				return "conf/" + script, data
			}
		}
	}
	jars, _ := filepath.Glob(filepath.Join(home, "plugins", "*.jar"))
	for i, jar := range jars {
		if i >= nacosJarScanLimit {
			break
		}
		archive, err := zip.OpenReader(jar)
		if err != nil {
			continue
		}
		for _, entry := range archive.File {
			for _, script := range platform.scripts {
				if path.Base(entry.Name) != script || entry.UncompressedSize64 > 1<<20 {
					continue
				}
				if reader, err := entry.Open(); err == nil {
					data, err := io.ReadAll(io.LimitReader(reader, 1<<20))
					reader.Close()
					if err == nil {
						archive.Close()
						return "plugins/" + filepath.Base(jar) + " 内的 " + entry.Name, data
					}
				}
			}
		}
		archive.Close()
	}
	return "", nil
}

var (
	nacosCreateTable = regexp.MustCompile(`(?is)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([^\s(]+)`)
	nacosDropTable   = regexp.MustCompile(`(?is)^\s*DROP\s+TABLE\s+IF\s+EXISTS\s+[^\s;]+\s*(CASCADE)?\s*$`)
	nacosSafeDDL     = regexp.MustCompile(`(?is)^\s*(CREATE\s+(UNIQUE\s+)?INDEX|CREATE\s+SEQUENCE|COMMENT\s+ON|ALTER\s+TABLE|INSERT\s+INTO)\s`)
	nacosTransaction = regexp.MustCompile(`(?is)^\s*(BEGIN|COMMIT|START\s+TRANSACTION)(\s+(TRANSACTION|WORK))?\s*$`)
	// The Oracle script of Nacos 3.2.4 puts NOT NULL before the default and
	// uses a reserved word as a column; Oracle accepts neither.
	nacosOracleDefault  = regexp.MustCompile(`(?i)\bNOT\s+NULL\s+DEFAULT\s+('[^']*'|[A-Za-z0-9_.+-]+)`)
	nacosOracleReserved = regexp.MustCompile(`(?i)([\s(,])resource([\s,)])`)
	nacosTrigger        = regexp.MustCompile(`(?is)^\s*CREATE\s+TRIGGER\s`)
	sqlServerGo         = regexp.MustCompile(`(?im)^[ \t]*GO[ \t]*\r?$`)
	sqlLeadingNoise     = regexp.MustCompile(`(?s)^(?:\s+|--[^\n]*(?:\n|$)|/\*.*?\*/)+`)
)

// nacosSchemaStatements splits a schema script and refuses anything that is not
// plain table creation. DROP statements are skipped, as the caller makes sure
// that none of the tables exists, and so is the script's transaction control.
func nacosSchemaStatements(kind string, script []byte) (statements, tables []string, err error) {
	script = bytes.TrimPrefix(script, []byte("\xef\xbb\xbf"))
	batches := []string{string(script)}
	if kind == "sqlserver" {
		batches = sqlServerGo.Split(string(script), -1)
	}
	for _, batch := range batches {
		parts := []string{batch}
		if !nacosTrigger.MatchString(sqlLeadingNoise.ReplaceAllString(batch, "")) {
			if parts, err = splitSQLStatements(kind, batch); err != nil {
				return nil, nil, err
			}
		}
		for _, part := range parts {
			statement := sqlLeadingNoise.ReplaceAllString(part, "")
			if strings.TrimSpace(statement) == "" || nacosDropTable.MatchString(statement) || nacosTransaction.MatchString(statement) {
				continue
			}
			if m := nacosCreateTable.FindStringSubmatch(statement); m != nil {
				if kind == "oracle" {
					statement = nacosOracleDefault.ReplaceAllString(statement, "DEFAULT $1 NOT NULL")
					outside := strings.Split(statement, "'") // even parts are not in a string
					for i := 0; i < len(outside); i += 2 {
						outside[i] = nacosOracleReserved.ReplaceAllString(outside[i], `$1"RESOURCE"$2`)
					}
					statement = strings.Join(outside, "'")
				}
				tables = append(tables, m[1])
			} else if !nacosSafeDDL.MatchString(statement) && !(kind == "sqlserver" && nacosTrigger.MatchString(statement)) {
				return nil, nil, fmt.Errorf("脚本含有建表以外的语句（%s…）", strings.Join(strings.Fields(statement)[:1], ""))
			}
			statements = append(statements, statement)
		}
	}
	if len(tables) == 0 {
		return nil, nil, fmt.Errorf("脚本里没有建表语句")
	}
	return statements, tables, nil
}

var nacosCoreTables = []string{"config_info", "his_config_info", "tenant_info", "users", "roles", "permissions"}

func nacosConn(db proto.NacosDatabase) (proto.DBConn, error) {
	if db.URL != "" {
		parsed, _, ok := parseNacosJDBCURL(db.Type, db.URL)
		if !ok {
			return proto.DBConn{}, fmt.Errorf("无法从 JDBC 地址得到单一的主机和库，不能在这里测试")
		}
		parsed.User, parsed.Password = db.User, db.Password
		db = parsed
	}
	return proto.DBConn{Name: "nacos", Type: db.Type, Host: db.Host, Port: db.Port, User: db.User, Password: db.Password, DBName: db.Name}, nil
}

func sqlTableExists(ctx context.Context, q sqlDataQuerier, table string) bool {
	rows, err := q.QueryContext(ctx, "SELECT 1 FROM "+table+" WHERE 1=0")
	if err != nil {
		return false
	}
	for rows.Next() {
	}
	err = rows.Err()
	rows.Close()
	return err == nil
}

func testNacosDatabase(home string, db proto.NacosDatabase) proto.NacosDatabaseTest {
	result := proto.NacosDatabaseTest{}
	if home != "" {
		result.Missing = nacosMissingJars(home, db.Type)
		result.Script, _ = nacosSchemaScript(home, db.Type)
	}
	c, err := nacosConn(db)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	ping, err := sqlPing(c)
	if err != nil {
		result.Error = redactSQLDataError(c, err).Error()
		return result
	}
	if ping["ok"] != true {
		result.Error = fmt.Sprint(ping["error"])
		return result
	}
	result.OK = true
	result.Version, _ = ping["version"].(string)
	result.LatencyMs, _ = ping["latency_ms"].(int64)
	pool, err := sqlOpen(c)
	if err != nil {
		return result
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	found := 0
	for _, table := range nacosCoreTables {
		if sqlTableExists(ctx, pool, table) {
			found++
		}
	}
	switch found {
	case 0:
		result.Tables = "none"
	case len(nacosCoreTables):
		result.Tables = "ready"
	default:
		result.Tables = "partial"
	}
	return result
}

// initNacosDatabase creates the tables in an empty database.
func initNacosDatabase(home string, db proto.NacosDatabase) (proto.NacosDatabaseTest, error) {
	script, content := nacosSchemaScript(home, db.Type)
	if script == "" {
		return proto.NacosDatabaseTest{}, fmt.Errorf("安装目录里没有 %s 的建表脚本", dbTypeLabel(db.Type))
	}
	var statements, tables []string
	var err error
	if strings.HasSuffix(script, nacosTranslated) {
		statements, tables, err = nacosSchemaForDM(content)
	} else {
		statements, tables, err = nacosSchemaStatements(db.Type, content)
	}
	if err != nil {
		return proto.NacosDatabaseTest{}, fmt.Errorf("%s 不能自动执行：%w，请用数据库工具执行", script, err)
	}
	for _, table := range tables {
		if schema, _, qualified := strings.Cut(strings.NewReplacer(`"`, "", "`", "", "[", "", "]", "").Replace(table), "."); qualified && !strings.EqualFold(schema, db.Name) {
			return proto.NacosDatabaseTest{}, fmt.Errorf("%s 固定写入模式 %s，与填写的 %q 不同，请用数据库工具执行", script, schema, db.Name)
		}
	}
	c, err := nacosConn(db)
	if err != nil {
		return proto.NacosDatabaseTest{}, err
	}
	pool, err := sqlOpen(c)
	if err != nil {
		return proto.NacosDatabaseTest{}, redactSQLDataError(c, err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := pool.PingContext(ctx); err != nil {
		return proto.NacosDatabaseTest{}, redactSQLDataError(c, err)
	}
	for _, table := range tables {
		if sqlTableExists(ctx, pool, table) {
			return proto.NacosDatabaseTest{}, fmt.Errorf("数据库里已有表 %s，没有执行建表", strings.Trim(table, "`\"[]"))
		}
	}
	created, err := runNacosSchema(ctx, pool, db.Type, statements)
	if err != nil {
		return proto.NacosDatabaseTest{}, redactSQLDataError(c, err)
	}
	result := testNacosDatabase(home, db)
	result.Created = created
	return result, nil
}

func runNacosSchema(ctx context.Context, pool *sql.DB, kind string, statements []string) (int, error) {
	var runner interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
	} = pool
	// Table creation is transactional only in these two.
	var tx *sql.Tx
	if kind == "postgresql" || kind == "sqlserver" {
		var err error
		if tx, err = pool.BeginTx(ctx, nil); err != nil {
			return 0, err
		}
		defer tx.Rollback()
		runner = tx
	}
	created := 0
	for i, statement := range statements {
		if _, err := runner.ExecContext(ctx, statement); err != nil {
			state := "已全部回滚"
			if tx == nil && i == 0 {
				state = "没有改动"
			} else if tx == nil {
				state = fmt.Sprintf("前 %d 条已执行且不能回滚，重试前请清空该库", i)
			}
			return 0, fmt.Errorf("建表第 %d 条失败，%s: %w", i+1, state, err)
		}
		if nacosCreateTable.MatchString(statement) {
			created++
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}
	return created, nil
}

// ---- action ----

func nacosInstallDir(spec *ServiceSpec) (string, error) {
	if spec.Kind != "nacos" {
		return "", fmt.Errorf("%s 不是 Nacos 服务", spec.Name)
	}
	var dirs []string
	if spec.WorkDir != "" {
		dirs = append(dirs, spec.WorkDir)
	}
	if spec.JarPath != "" {
		dirs = append(dirs, filepath.Dir(filepath.Dir(spec.JarPath)))
	}
	for _, dir := range dirs {
		if info, err := os.Stat(filepath.Join(dir, "conf", "application.properties")); err == nil && info.Mode().IsRegular() {
			return dir, nil
		}
	}
	return "", fmt.Errorf("没有找到 Nacos 的 conf/application.properties")
}

func (c *Connector) NacosDatabase(name string, p proto.NacosDatabasePayload) (any, error) {
	if p.Op != "get" && p.Op != "test" && p.Op != "set" && p.Op != "init" {
		return nil, fmt.Errorf("不支持的操作 %q", p.Op)
	}
	if name == "" {
		if p.Op != "test" || p.DB.KeepPassword || p.DB.Type == "" {
			return nil, fmt.Errorf("请先部署 Nacos 服务")
		}
		if err := validateNacosDatabase(p.DB); err != nil {
			return nil, err
		}
		return testNacosDatabase("", p.DB), nil
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	spec := sup.Spec()
	home, err := nacosInstallDir(spec)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(home, "conf", "application.properties")
	if p.Op == "set" {
		nacosDatabaseMu.Lock()
		defer nacosDatabaseMu.Unlock()
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	mode, _ := nacosDefaultMode(spec)
	info, _, password := nacosDatabaseInfo(data, mode)
	if p.Op == "get" {
		info.Missing = nacosMissingJars(home, info.DB.Type)
		return info, nil
	}
	if p.Revision != info.Revision {
		return nil, fmt.Errorf("application.properties 已被修改，请重新打开后再操作")
	}
	if err := validateNacosDatabase(p.DB); err != nil {
		return nil, err
	}
	if p.DB.KeepPassword {
		p.DB.Password = password
	}
	switch p.Op {
	case "test", "init":
		if p.DB.Type == "" {
			return nil, fmt.Errorf("内置数据库不需要测试")
		}
		if p.Op == "test" {
			return testNacosDatabase(home, p.DB), nil
		}
		return initNacosDatabase(home, p.DB)
	}
	if info.ReadOnly != "" {
		return nil, fmt.Errorf("%s", info.ReadOnly)
	}
	if p.DB.Type == "" && info.Mode == "cluster" {
		return nil, fmt.Errorf("集群模式必须使用外部数据库，请先切换为单机模式")
	}
	if missing := nacosMissingJars(home, p.DB.Type); len(missing) > 0 && !p.Force {
		return nil, fmt.Errorf("缺少%s，请先上传到 plugins 目录", strings.Join(missing, "、"))
	}
	if p.DB.Type == "dm" {
		if err := ensureNacosDMPlugin(home); err != nil && !p.Force {
			return nil, err
		}
	}
	if err := backupConfigFile(file, file+".bak"); err != nil {
		return nil, fmt.Errorf("备份 application.properties 失败: %w", err)
	}
	p.DB.KeepPassword = false
	written, err := writeNacosDatabase(file, p.DB, spec.NacosMajor)
	if err != nil {
		return nil, err
	}
	// Below the Agent's own directory nobody else needs to read the password;
	// an adopted installation keeps its permissions.
	if pathInside(c.paths.AppsDir(), file) {
		if err := os.Chmod(file, 0o600); err != nil {
			return nil, err
		}
		_ = os.Chmod(file+".bak", 0o600)
	}
	updated, _, _ := nacosDatabaseInfo(written, mode)
	updated.Missing = nacosMissingJars(home, p.DB.Type)
	return updated, nil
}
