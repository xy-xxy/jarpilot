package agent

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

func writeJar(t *testing.T, file string, entries map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(out)
	for name, data := range entries {
		w, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNacosJDBCURLRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		db   proto.NacosDatabase
		want string
	}{
		{proto.NacosDatabase{Type: "mysql", Host: "10.0.0.5", Port: 3306, Name: "nacos"}, "jdbc:mysql://10.0.0.5:3306/nacos?characterEncoding=utf8"},
		{proto.NacosDatabase{Type: "mysql", Host: "fe80::1", Port: 3306, Name: "nacos"}, "jdbc:mysql://[fe80::1]:3306/nacos?"},
		{proto.NacosDatabase{Type: "postgresql", Host: "pg", Port: 5432, Name: "nacos"}, "jdbc:postgresql://pg:5432/nacos?tcpKeepAlive=true"},
		{proto.NacosDatabase{Type: "oracle", Host: "ora", Port: 1521, Name: "FREEPDB1"}, "jdbc:oracle:thin:@//ora:1521/FREEPDB1"},
		{proto.NacosDatabase{Type: "sqlserver", Host: "ms", Port: 1433, Name: "nacos"}, "jdbc:sqlserver://ms:1433;databaseName=nacos;encrypt=false;trustServerCertificate=true"},
		{proto.NacosDatabase{Type: "dm", Host: "dm", Port: 5236, Name: "NACOS"}, "jdbc:dm://dm:5236?schema=NACOS&compatibleMode=mysql&ignoreCase=true&ENCODING=utf-8"},
		{proto.NacosDatabase{Type: "dm", Host: "dm", Port: 5236}, "jdbc:dm://dm:5236?compatibleMode=mysql"},
	} {
		got := nacosJDBCURL(tc.db, nacosPlatforms[tc.db.Type].params)
		if !strings.HasPrefix(got, tc.want) {
			t.Errorf("URL = %s, want %s", got, tc.want)
		}
		back, tail, ok := parseNacosJDBCURL(tc.db.Type, got)
		if !ok || back != tc.db || nacosJDBCURL(back, tail) != got {
			t.Errorf("%s parsed as %+v %q %v", got, back, tail, ok)
		}
	}
	for kind, raw := range map[string]string{
		"mysql":     "jdbc:mysql://a:3306,b:3306/nacos",
		"oracle":    "jdbc:oracle:thin:@ora:1521:ORCL",
		"sqlserver": `jdbc:sqlserver://host\SQLEXPRESS;databaseName=nacos`,
		"dm":        "jdbc:dm://GroupName?GroupName=(a:5236,b:5236)&schema=a b",
	} {
		if db, _, ok := parseNacosJDBCURL(kind, raw); ok {
			t.Errorf("%s was reduced to %+v", raw, db)
		}
	}
	// A readme example of the DM plugin.
	if db, _, ok := parseNacosJDBCURL("dm", "jdbc:dm://127.0.0.1:5236/DMSERVER?schema=NACOS&compatibleMode=mysql"); !ok || db.Name != "NACOS" {
		t.Errorf("DM README URL: %+v %v", db, ok)
	}
}

func TestNacosDatabaseValidation(t *testing.T) {
	good := proto.NacosDatabase{Type: "postgresql", Host: "h", Port: 5432, Name: "nacos", User: "u", Password: "p"}
	if err := validateNacosDatabase(good); err != nil {
		t.Fatal(err)
	}
	if err := validateNacosDatabase(proto.NacosDatabase{}); err != nil {
		t.Fatalf("embedded database: %v", err)
	}
	for name, change := range map[string]func(*proto.NacosDatabase){
		"type":            func(d *proto.NacosDatabase) { d.Type = "h2" },
		"host":            func(d *proto.NacosDatabase) { d.Host = "h/x?y=" },
		"port":            func(d *proto.NacosDatabase) { d.Port = 70000 },
		"name":            func(d *proto.NacosDatabase) { d.Name = "a;b" },
		"no name":         func(d *proto.NacosDatabase) { d.Name = "" },
		"user":            func(d *proto.NacosDatabase) { d.User = "" },
		"line break":      func(d *proto.NacosDatabase) { d.Password = "a\nserver.port=1" },
		"placeholder":     func(d *proto.NacosDatabase) { d.User = "${HOME}" },
		"foreign URL":     func(d *proto.NacosDatabase) { d.URL = "jdbc:mysql://h/x" },
		"URL line break":  func(d *proto.NacosDatabase) { d.URL = "jdbc:postgresql://h/x\nserver.port=1" },
		"URL placeholder": func(d *proto.NacosDatabase) { d.URL = "jdbc:postgresql://${HOME}/x" },
	} {
		bad := good
		change(&bad)
		if err := validateNacosDatabase(bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestNacosDatabaseSwitching(t *testing.T) {
	home := nacosHome(t, "server.port=8848\r\n# db.num=1\r\nspring.sql.init.platform=mysql\r\ndb.num=1\r\ndb.url.0=jdbc:mysql://old:3306/nacos?useSSL=true\r\ndb.user=root\r\ndb.password=s\\\\e,cret\r\ndb.pool.config.maximumPoolSize=20\r\n")
	file := filepath.Join(home, "conf", "application.properties")
	if err := os.Chmod(file, 0o640); err != nil {
		t.Fatal(err)
	}
	read := func() (proto.NacosDatabaseInfo, string) {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		info, _, password := nacosDatabaseInfo(data, "standalone")
		return info, password
	}
	info, password := read()
	if info.DB != (proto.NacosDatabase{Type: "mysql", Host: "old", Port: 3306, Name: "nacos", User: "root"}) || !info.PasswordSet || password != `s\e,cret` || info.ReadOnly != "" {
		t.Fatalf("info = %+v %q", info, password)
	}
	if encoded, _ := json.Marshal(info); strings.Contains(string(encoded), "cret") {
		t.Fatalf("the password left the Agent: %s", encoded)
	}
	// Same database, other host: parameters and password stay.
	if _, err := writeNacosDatabase(file, proto.NacosDatabase{Type: "mysql", Host: "new", Port: 3307, Name: "nacos", User: "root", KeepPassword: true}, 3); err != nil {
		t.Fatal(err)
	}
	text := readString(t, file)
	for _, want := range []string{"server.port=8848\r\n# db.num=1\r\n", "db.url.0=jdbc:mysql://new:3307/nacos?useSSL=true\r\n", "db.user.0=root\r\n", `db.password.0=s\\e,cret` + "\r\n", "db.pool.config.maximumPoolSize=20\r\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("properties miss %q:\n%s", want, text)
		}
	}
	// A plain key next to the indexed one would win or fail to bind.
	if strings.Contains(text, "\ndb.password=") || strings.Contains(text, "\ndb.user=") || strings.Contains(text, "spring.datasource.platform") || strings.Contains(text, "driverClassName") {
		t.Fatalf("unexpected keys:\n%s", text)
	}
	if info, err := os.Stat(file); err != nil || installOS != "windows" && info.Mode().Perm() != 0o640 {
		t.Fatalf("mode changed: %v %v", info.Mode(), err)
	}
	for _, db := range []proto.NacosDatabase{
		{Type: "oracle", Host: "o", Port: 1521, Name: "XE", User: "n", Password: "1"},
		{Type: "dm", Host: "d", Port: 5236, Name: "NACOS", User: "n", Password: "2"},
		{Type: "sqlserver", Host: "s", Port: 1433, Name: "nacos", User: "n", Password: "3"},
		{Type: "postgresql", URL: "jdbc:postgresql://a:1,b:2/nacos?targetServerType=primary", User: "n", Password: "4"},
		{Type: "mysql", Host: "m", Port: 3306, Name: "nacos", User: "n", Password: "5"},
	} {
		if _, err := writeNacosDatabase(file, db, 3); err != nil {
			t.Fatal(err)
		}
		values := nacosProperties(readString(t, file))
		wantDriver := nacosPlatforms[db.Type].driver
		if db.Type == "mysql" {
			wantDriver = ""
		}
		if values["spring.sql.init.platform"] != db.Type || values["db.num"] != "1" || values["db.password.0"] != db.Password || values["db.pool.config.driverClassName"] != wantDriver || values["db.pool.config.connectionTestQuery"] != nacosPlatforms[db.Type].testQuery {
			t.Errorf("%s: %v", db.Type, values)
		}
		got, password := read()
		db.Password = ""
		if got.DB != db || password == "" {
			t.Errorf("read back %+v, want %+v", got.DB, db)
		}
	}
	// Back to the embedded database: nothing of the password remains.
	if _, err := writeNacosDatabase(file, proto.NacosDatabase{}, 3); err != nil {
		t.Fatal(err)
	}
	if got, _ := read(); got.DB.Type != "" || got.PasswordSet {
		t.Errorf("embedded: %+v", got)
	}
	text = readString(t, file)
	if strings.Contains(text, "password") || !strings.Contains(text, "# db.url.0=jdbc:mysql://m:3306") || !strings.Contains(text, "\r\ndb.pool.config.maximumPoolSize=20\r\n") {
		t.Errorf("embedded properties:\n%s", text)
	}
	if _, err := updateNacosProperties("db.url.0=jdbc:\\\n  mysql\n", map[string]string{"db.url.0": "x"}, nil); err == nil {
		t.Error("a continued line was cut in half")
	}
}

func TestNacosDatabaseInfoVariants(t *testing.T) {
	for name, tc := range map[string]struct {
		properties, mode, kind, readOnly string
	}{
		"nothing":            {"server.port=1\n", "standalone", "", ""},
		"cluster default":    {"db.num=1\ndb.url.0=jdbc:mysql://h/nacos\ndb.user=a\n", "cluster", "mysql", ""},
		"standalone ignores": {"db.num=1\ndb.url.0=jdbc:mysql://h/nacos\n", "standalone", "", ""},
		"brackets":           {"spring.datasource.platform=mysql\ndb.num=1\ndb.url[0]=jdbc:mysql://h/nacos\ndb.user[0]=a\n", "standalone", "mysql", ""},
		"two databases":      {"spring.sql.init.platform=mysql\ndb.num=2\ndb.url.0=jdbc:mysql://h/nacos\n", "cluster", "mysql", "db.num"},
		"unknown platform":   {"spring.sql.init.platform=kingbase\ndb.num=1\ndb.url.0=jdbc:kingbase8://h/nacos\n", "cluster", "kingbase", "kingbase"},
		"derby":              {"spring.sql.init.platform=derby\ndb.num=1\n", "standalone", "", ""},
	} {
		info, _, _ := nacosDatabaseInfo([]byte(tc.properties), tc.mode)
		if info.DB.Type != tc.kind || (tc.readOnly == "") != (info.ReadOnly == "") || !strings.Contains(info.ReadOnly, tc.readOnly) {
			t.Errorf("%s: %+v", name, info)
		}
	}
}

func TestNacosMissingJarsAndScripts(t *testing.T) {
	home := t.TempDir()
	server := filepath.Join(home, "target", "nacos-server.jar")
	if got := nacosMissingJars(home, "mysql"); len(got) != 0 {
		t.Errorf("MySQL needs nothing: %v", got)
	}
	if got := strings.Join(nacosMissingJars(home, "dm"), " "); !strings.Contains(got, "2.2") || !strings.Contains(got, "DmJdbcDriver") {
		t.Errorf("no package: %s", got)
	}
	writeJar(t, server, map[string]string{"BOOT-INF/lib/nacos-datasource-plugin-3.2.4.jar": "", "BOOT-INF/lib/mysql-connector-j-8.2.0.jar": ""})
	for kind, want := range map[string]string{"postgresql": "nacos-datasource-plugin-postgresql", "oracle": "ojdbc8", "sqlserver": "mssql", "dm": "nacos-dm"} {
		if got := nacosMissingJars(home, kind); len(got) != 2 || !strings.Contains(strings.Join(got, " "), want) {
			t.Errorf("%s: %v", kind, got)
		}
	}
	plugins := filepath.Join(home, "plugins")
	writeJar(t, filepath.Join(plugins, "any.jar"), map[string]string{"com/alibaba/nacos/plugin/datasource/impl/mssql/ConfigInfoMapperBySqlServer.class": "", "schema/nacos-mssql.sql": "CREATE TABLE config_info (id int)"})
	if err := os.WriteFile(filepath.Join(plugins, "broken.jar"), []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := nacosMissingJars(home, "sqlserver"); len(got) != 1 || !strings.Contains(got[0], "mssql-jdbc") {
		t.Errorf("driver still missing: %v", got)
	}
	writeJar(t, filepath.Join(plugins, "driver.jar"), map[string]string{"com/microsoft/sqlserver/jdbc/SQLServerDriver.class": ""})
	if got := nacosMissingJars(home, "sqlserver"); len(got) != 0 {
		t.Errorf("complete: %v", got)
	}
	if name, data := nacosSchemaScript(home, "sqlserver"); !strings.Contains(name, "any.jar") || len(data) == 0 {
		t.Errorf("script in plugin: %q", name)
	}
	if name, _ := nacosSchemaScript(home, "dm"); name != "" {
		t.Errorf("unexpected script %q", name)
	}
}

func TestNacosSchemaStatements(t *testing.T) {
	statements, tables, err := nacosSchemaStatements("postgresql", []byte("\xef\xbb\xbf/* license; */\n-- t\nBEGIN;\nDROP TABLE IF EXISTS \"config_info\";\nCREATE TABLE \"config_info\" (a text DEFAULT ';');\nCOMMENT ON TABLE \"config_info\" IS 'x';\nCOMMIT;\n-- end\n"))
	if err != nil || len(statements) != 2 || len(tables) != 1 || tables[0] != `"config_info"` {
		t.Fatalf("%q %q %v", statements, tables, err)
	}
	statements, tables, err = nacosSchemaStatements("sqlserver", []byte("CREATE TABLE a (b int);\r\nINSERT INTO a VALUES (1);\r\nGO\r\n-- x\r\nCREATE TRIGGER t ON a AFTER UPDATE AS BEGIN SET NOCOUNT ON; UPDATE a SET b=1; END\r\n"))
	if err != nil || len(statements) != 3 || len(tables) != 1 || !strings.Contains(statements[2], "SET NOCOUNT ON; UPDATE") {
		t.Fatalf("%q %q %v", statements, tables, err)
	}
	statements, _, err = nacosSchemaStatements("oracle", []byte("CREATE TABLE permissions (role VARCHAR2(50) NOT NULL,\n resource VARCHAR2(255) NOT NULL,\n resource_type VARCHAR2(9) DEFAULT ' resource ',\n at TIMESTAMP NOT NULL DEFAULT SYSTIMESTAMP, n NUMBER(1) NOT NULL DEFAULT 1,\n UNIQUE (role, resource));COMMENT ON TABLE permissions IS 'a resource b'"))
	if want := []string{"CREATE TABLE permissions (role VARCHAR2(50) NOT NULL,\n \"RESOURCE\" VARCHAR2(255) NOT NULL,\n resource_type VARCHAR2(9) DEFAULT ' resource ',\n at TIMESTAMP DEFAULT SYSTIMESTAMP NOT NULL, n NUMBER(1) DEFAULT 1 NOT NULL,\n UNIQUE (role, \"RESOURCE\"))", "COMMENT ON TABLE permissions IS 'a resource b'"}; err != nil || !reflect.DeepEqual(statements, want) {
		t.Fatalf("Oracle: %q %v", statements, err)
	}
	for kind, script := range map[string]string{
		"mysql":      "CREATE TABLE a (b int); DROP DATABASE nacos;",
		"oracle":     "BEGIN EXECUTE IMMEDIATE 'DROP TABLE config_info'; END; CREATE TABLE a (b int);",
		"postgresql": "CREATE TABLE a (b int); DELETE FROM a;",
		"dm":         "SELECT 1",
	} {
		if _, _, err := nacosSchemaStatements(kind, []byte(script)); err == nil {
			t.Errorf("%s accepted %q", kind, script)
		}
	}
}

func TestNacosDatabaseAction(t *testing.T) {
	c, base := removeFixture(t)
	home := filepath.Join(base, "apps", "n", "nacos")
	writeTree(t, home, "target/nacos-server.jar")
	for name, data := range map[string]string{"bin/startup.sh": "MODE=cluster\n", "conf/application.properties": "server.port=8848\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustAdd(t, c, &ServiceSpec{Name: "n", Kind: "nacos", NacosMajor: 2, JarPath: filepath.Join(home, "target", "nacos-server.jar"), WorkDir: home})
	out, err := c.NacosDatabase("n", proto.NacosDatabasePayload{Op: "get"})
	if err != nil {
		t.Fatal(err)
	}
	info := out.(proto.NacosDatabaseInfo)
	if info.DB.Type != "" || info.Mode != "cluster" || info.Revision == "" {
		t.Fatalf("info = %+v", info)
	}
	db := proto.NacosDatabase{Type: "mysql", Host: "127.0.0.1", Port: 1, Name: "nacos", User: "u", Password: "p"}
	for name, p := range map[string]proto.NacosDatabasePayload{
		"stale":            {Op: "set", DB: db, Revision: "old"},
		"embedded cluster": {Op: "set", Revision: info.Revision},
		"missing jars":     {Op: "set", Revision: info.Revision, DB: proto.NacosDatabase{Type: "dm", Host: "h", Port: 1, Name: "N", User: "u"}},
		"test embedded":    {Op: "test", Revision: info.Revision},
		"unknown":          {Op: "drop", Revision: info.Revision},
		"init no script":   {Op: "init", DB: db, Revision: info.Revision},
	} {
		if _, err := c.NacosDatabase("n", p); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if readString(t, home, "conf", "application.properties") != "server.port=8848\n" {
		t.Fatal("a refused change was written")
	}
	out, err = c.NacosDatabase("n", proto.NacosDatabasePayload{Op: "set", DB: db, Revision: info.Revision})
	if err != nil {
		t.Fatal(err)
	}
	saved := out.(proto.NacosDatabaseInfo)
	if saved.DB.Host != "127.0.0.1" || saved.DB.Password != "" || !saved.PasswordSet || saved.Revision == info.Revision {
		t.Fatalf("saved = %+v", saved)
	}
	for _, name := range []string{"application.properties", "application.properties.bak"} {
		if stat, err := os.Stat(filepath.Join(home, "conf", name)); err != nil || installOS != "windows" && stat.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, stat.Mode(), err)
		}
	}
	if readString(t, home, "conf", "application.properties.bak") != "server.port=8848\n" {
		t.Error("backup is not the previous file")
	}
	// Nothing listens on port 1: the answer is a result, not an error.
	out, err = c.NacosDatabase("n", proto.NacosDatabasePayload{Op: "test", DB: proto.NacosDatabase{Type: "mysql", Host: "127.0.0.1", Port: 1, Name: "nacos", User: "u", KeepPassword: true}, Revision: saved.Revision})
	if err != nil || out.(proto.NacosDatabaseTest).OK || out.(proto.NacosDatabaseTest).Error == "" {
		t.Errorf("test = %+v %v", out, err)
	}
	if _, err := c.NacosDatabase("n", proto.NacosDatabasePayload{Op: "set", Force: true, Revision: saved.Revision, DB: proto.NacosDatabase{Type: "dm", Host: "h", Port: 1, Name: "N", User: "u", KeepPassword: true}}); err != nil {
		t.Errorf("forced save: %v", err)
	}
	if values := nacosProperties(readString(t, home, "conf", "application.properties")); values["spring.datasource.platform"] != "dm" || values["db.password.0"] != "p" {
		t.Errorf("values = %v", values)
	}
	for name, p := range map[string]proto.NacosDatabasePayload{"get": {Op: "get"}, "set": {Op: "set", DB: db}, "keep": {Op: "test", DB: proto.NacosDatabase{Type: "mysql", Host: "h", Port: 1, Name: "n", User: "u", KeepPassword: true}}} {
		if _, err := c.NacosDatabase("", p); err == nil {
			t.Errorf("%s without a service was accepted", name)
		}
	}
	mustAdd(t, c, &ServiceSpec{Name: "plain", JarPath: filepath.Join(base, "x.jar")})
	if _, err := c.NacosDatabase("plain", proto.NacosDatabasePayload{Op: "get"}); err == nil {
		t.Error("another kind of service was accepted")
	}
}
