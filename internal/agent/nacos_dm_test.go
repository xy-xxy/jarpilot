package agent

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// parseClass walks a class file like a JVM would and returns its constants and
// method names.
func parseClass(t *testing.T, data []byte) (version uint16, names []string, methods int) {
	t.Helper()
	r := bytes.NewReader(data)
	u1 := func() (v uint8) { _ = binary.Read(r, binary.BigEndian, &v); return }
	u2 := func() (v uint16) { _ = binary.Read(r, binary.BigEndian, &v); return }
	u4 := func() (v uint32) { _ = binary.Read(r, binary.BigEndian, &v); return }
	if u4() != 0xcafebabe {
		t.Fatal("magic")
	}
	u2()
	version = u2()
	count := u2()
	kinds := make([]byte, count)
	refs := map[uint16][2]uint16{}
	for i := uint16(1); i < count; i++ {
		kinds[i] = u1()
		switch kinds[i] {
		case 1:
			text := make([]byte, u2())
			if _, err := r.Read(text); err != nil {
				t.Fatal(err)
			}
			names = append(names, string(text))
		case 7, 8:
			refs[i] = [2]uint16{u2()}
		case 10, 12:
			refs[i] = [2]uint16{u2(), u2()}
		default:
			t.Fatalf("constant %d has tag %d", i, kinds[i])
		}
	}
	want := map[byte][]byte{7: {1}, 8: {1}, 10: {7, 12}, 12: {1, 1}}
	for i, ref := range refs {
		for n, kind := range want[kinds[i]] {
			if ref[n] == 0 || ref[n] >= count || kinds[ref[n]] != kind {
				t.Fatalf("constant %d refers to %d", i, ref[n])
			}
		}
	}
	u2()
	if self, super := u2(), u2(); kinds[self] != 7 || kinds[super] != 7 {
		t.Fatal("class references")
	}
	u2()
	u2()
	methods = int(u2())
	for i := 0; i < methods; i++ {
		u2()
		u2()
		u2()
		for attributes := u2(); attributes > 0; attributes-- {
			u2()
			body := make([]byte, u4())
			if _, err := r.Read(body); err != nil {
				t.Fatal(err)
			}
			if code := binary.BigEndian.Uint32(body[4:]); int(code)+12 != len(body) {
				t.Fatalf("code length %d in an attribute of %d", code, len(body))
			}
		}
	}
	if u2() != 0 || r.Len() != 0 {
		t.Fatalf("%d bytes left", r.Len())
	}
	return version, names, methods
}

func TestNacosDMPluginFollowsTheInstalledMappers(t *testing.T) {
	const mysql = "com.alibaba.nacos.plugin.datasource.impl.mysql."
	service := "# license\n\n" + mysql + "ConfigInfoMapperByMySql # x\n" + mysql + "GroupCapacityMapperByMysql\ncom.alibaba.nacos.plugin.datasource.impl.derby.ConfigInfoMapperByDerby\n"
	newer := t.TempDir() // 3.2: mappers in plugins/
	writeJar(t, filepath.Join(newer, "plugins", "nacos-datasource-plugin-mysql-3.2.4.jar"), map[string]string{nacosMapperService: service, nacosDialectSuper + ".class": ""})
	older := t.TempDir() // before: inside the server JAR, without dialects
	writeJar(t, filepath.Join(older, "inner.jar"), map[string]string{nacosMapperService: service})
	inner, err := os.ReadFile(filepath.Join(older, "inner.jar"))
	if err != nil {
		t.Fatal(err)
	}
	writeJar(t, filepath.Join(older, "target", "nacos-server.jar"), map[string]string{"BOOT-INF/lib/nacos-datasource-plugin-2.5.1.jar": string(inner), "BOOT-INF/lib/broken-nacos.jar": "x"})
	for home, classes := range map[string][]string{
		newer: {"DmConfigInfoMapperByMySql", "DmDatabaseDialect", "DmGroupCapacityMapperByMysql"},
		older: {"DmConfigInfoMapperByMySql", "DmGroupCapacityMapperByMysql"},
	} {
		data, err := buildNacosDMPlugin(home)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := buildNacosDMPlugin(home)
		if !bytes.Equal(data, again) {
			t.Error("the plugin is not reproducible")
		}
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, entry := range archive.File {
			content, err := readZipEntry(entry, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(entry.Name, ".class") {
				name := strings.TrimSuffix(filepath.Base(entry.Name), ".class")
				got = append(got, name)
				version, names, methods := parseClass(t, content)
				super := strings.ReplaceAll(mysql, ".", "/") + strings.TrimPrefix(name, "Dm")
				if name == "DmDatabaseDialect" {
					super = nacosDialectSuper
				}
				if joined := "\n" + strings.Join(names, "\n") + "\n"; version != 49 || methods != 4 || !strings.Contains(joined, "\n"+super+"\n") || !strings.Contains(joined, "\ndm\n") {
					t.Errorf("%s: version %d, %d methods, %q", name, version, methods, names)
				}
			}
			if entry.Name == nacosMapperService && string(content) != "com.jarpilot.nacos.dm.DmConfigInfoMapperByMySql\ncom.jarpilot.nacos.dm.DmGroupCapacityMapperByMysql\n" {
				t.Errorf("services: %s", content)
			}
		}
		if len(got) != len(classes) {
			t.Errorf("classes %v, want %v", got, classes)
		}
		// Only the driver is left for the operator.
		if missing := nacosMissingJars(home, "dm"); len(missing) != 1 || !strings.Contains(missing[0], "DmJdbcDriver18") {
			t.Errorf("missing = %v", missing)
		}
		if err := ensureNacosDMPlugin(home); err != nil {
			t.Fatal(err)
		}
		written := filepath.Join(home, "plugins", nacosDMPlugin)
		if installed, err := os.ReadFile(written); err != nil || !bytes.Equal(installed, data) {
			t.Errorf("installed plugin differs: %v", err)
		}
		if err := ensureNacosDMPlugin(home); err != nil || len(nacosMissingJars(home, "dm")) != 1 {
			t.Errorf("second run: %v", err)
		}
	}
	// Somebody else's plugin wins; two would register the same tables.
	other := t.TempDir()
	writeJar(t, filepath.Join(other, "plugins", "nacos-dm.jar"), map[string]string{"com/alibaba/nacos/plugin/datasource/impl/dm/X.class": "", nacosMapperService: service})
	if err := ensureNacosDMPlugin(other); err != nil || exists(filepath.Join(other, "plugins", nacosDMPlugin)) {
		t.Errorf("a second plugin was installed: %v", err)
	}
	if _, err := buildNacosDMPlugin(t.TempDir()); err == nil {
		t.Error("a plugin without mappers was built")
	}
}

func TestNacosSchemaForDM(t *testing.T) {
	statements, tables, err := nacosSchemaForDM([]byte("\xef\xbb\xbf/* license */\nDROP TABLE IF EXISTS `config_info`;\nCREATE TABLE `config_info` (\n" +
		"`id` bigint(20) unsigned NOT NULL AUTO_INCREMENT COMMENT 'id, (x)',\n`data_id` varchar(255) NOT NULL DEFAULT 'a,b' COMMENT 'it''s',\n`content` longtext NOT NULL,\n" +
		"`src_user` text COMMENT 'u',\n`quota` int(10) unsigned NOT NULL DEFAULT '0' COMMENT '配额，0表示',\n`at` datetime(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),\n" +
		"`note` varchar(8) default NULL,\nPRIMARY KEY (`id`),\nUNIQUE KEY `uk` (`data_id`(10),`quota`),\nKEY `idx` (`at` DESC)\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='x(y)';\n" +
		"CREATE TABLE users (username varchar(50) NOT NULL PRIMARY KEY, enabled boolean NOT NULL, UNIQUE INDEX `i` (`username` ASC) USING BTREE);\nINSERT INTO users (`username`, enabled) VALUES ('nacos', TRUE);"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"CREATE TABLE \"CONFIG_INFO\" (\n  \"ID\" BIGINT IDENTITY(1,1) NOT NULL,\n  \"DATA_ID\" VARCHAR(255 CHAR) DEFAULT 'a,b' NOT NULL,\n  \"CONTENT\" CLOB NOT NULL,\n  \"SRC_USER\" VARCHAR(512 CHAR),\n  \"QUOTA\" INT DEFAULT 0 NOT NULL,\n  \"AT\" TIMESTAMP(3) DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,\n  \"NOTE\" VARCHAR(8 CHAR),\n  PRIMARY KEY (\"ID\")\n)",
		`CREATE UNIQUE INDEX "CONFIG_INFO_UK" ON "CONFIG_INFO" ("DATA_ID", "QUOTA")`,
		`CREATE INDEX "CONFIG_INFO_IDX" ON "CONFIG_INFO" ("AT")`,
		"CREATE TABLE \"USERS\" (\n  \"USERNAME\" VARCHAR(50 CHAR) NOT NULL PRIMARY KEY,\n  \"ENABLED\" TINYINT NOT NULL\n)",
		`CREATE UNIQUE INDEX "USERS_I" ON "USERS" ("USERNAME")`,
		"INSERT INTO users (username, enabled) VALUES ('nacos', TRUE)",
	}
	if !reflect.DeepEqual(statements, want) || !reflect.DeepEqual(tables, []string{`"CONFIG_INFO"`, `"USERS"`}) {
		t.Fatalf("translated:\n%s\n%v", strings.Join(statements, "\n"), tables)
	}
	for _, script := range []string{
		"CREATE TABLE a (b geometry NOT NULL);",
		"CREATE TABLE a (b int); DELETE FROM a;",
		"CREATE TABLE a (b int, CONSTRAINT f FOREIGN KEY (b) REFERENCES c(d));",
		"CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.b=1;",
		"SELECT 1;",
	} {
		if statements, _, err := nacosSchemaForDM([]byte(script)); err == nil {
			t.Errorf("%s was translated to %q", script, statements)
		}
	}
}

func TestNacosDeployWithDMInstallsThePlugin(t *testing.T) {
	home := nacosHome(t, "server.port=8848\n")
	writeJar(t, filepath.Join(home, "plugins", "nacos-datasource-plugin-mysql-3.2.4.jar"), map[string]string{nacosMapperService: "com.alibaba.nacos.plugin.datasource.impl.mysql.ConfigInfoMapperByMySql\n"})
	if err := os.WriteFile(filepath.Join(home, "conf", "mysql-schema.sql"), []byte("CREATE TABLE `config_info` (`id` bigint NOT NULL);"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := proto.NacosInstallPayload{Major: 3, Mode: "standalone", DB: &proto.NacosDatabase{Type: "dm", Host: "dm", Port: 5236, Name: "NACOS", User: "n", Password: "p"}}
	if err := configureNacosMode(home, p); err != nil {
		t.Fatal(err)
	}
	values := nacosProperties(readString(t, home, "conf", "application.properties"))
	if !exists(filepath.Join(home, "plugins", nacosDMPlugin)) || values["spring.sql.init.platform"] != "dm" || values["db.pool.config.driverClassName"] != "dm.jdbc.driver.DmDriver" {
		t.Fatalf("settings = %v", values)
	}
	if name, _ := nacosSchemaScript(home, "dm"); name != "conf/mysql-schema.sql"+nacosTranslated {
		t.Errorf("script = %s", name)
	}
	p.Start = true
	if err := configureNacosMode(home, p); err == nil || !strings.Contains(err.Error(), "DmJdbcDriver18") {
		t.Errorf("start without the driver: %v", err)
	}
	writeJar(t, filepath.Join(home, "plugins", "DmJdbcDriver18.jar"), map[string]string{"dm/jdbc/driver/DmDriver.class": ""})
	if err := configureNacosMode(home, p); err != nil {
		t.Errorf("with the driver: %v", err)
	}
}

func TestNacosStatementMethods(t *testing.T) {
	const base, mapper = nacosMySQLMappers + "Base", nacosMySQLMappers + "Mapper"
	result := ")L" + nacosMapperResult + ";"
	set := nacosMySQLSet{classes: map[string][]byte{
		base:   nacosDMClass(base, "java/lang/Object", "getDataSource", "getPrimaryKeyGeneratedKeys", []javaMethod{{"inherited", "(Lx/Context;" + result}, {"find", "(Lx/Context;" + result}}),
		mapper: nacosDMClass(mapper, base, "getDataSource", "getPrimaryKeyGeneratedKeys", []javaMethod{{"find", "(Lx/Context;" + result}, {"old", "(J[[IDLjava/util/List;Z)Ljava/lang/String;"}}),
	}}
	methods, err := set.statementMethods(mapper)
	if want := []javaMethod{{"find", "(Lx/Context;" + result}, {"inherited", "(Lx/Context;" + result}, {"old", "(J[[IDLjava/util/List;Z)Ljava/lang/String;"}}; err != nil || !reflect.DeepEqual(methods, want) {
		t.Fatalf("methods = %v %v", methods, err)
	}
	code, locals := javaLoads("(J[[IDLjava/util/List;Z)Ljava/lang/String;")
	if want := []byte{0x16, 1, 0x19, 3, 0x18, 4, 0x19, 6, 0x15, 7}; !bytes.Equal(code, want) || locals != 8 {
		t.Errorf("loads = %v, %d locals", code, locals)
	}
	if _, _, count := parseClass(t, nacosDMClass("a/B", mapper, "getDataSource", "getPrimaryKeyGeneratedKeys", methods)); count != 4+len(methods) {
		t.Errorf("%d methods", count)
	}
	for _, data := range [][]byte{nil, []byte("not a class"), set.classes[mapper][:40]} {
		if _, err := parseJavaClass(data); err == nil {
			t.Errorf("%d bytes were accepted as a class", len(data))
		}
	}
	set.classes[mapper] = set.classes[mapper][:60]
	if _, err := set.statementMethods(mapper); err == nil {
		t.Error("a damaged mapper was skipped silently")
	}
}

// The generated classes must load and rewrite on a real JVM. The statements are
// those of Nacos 3.2.4, which were run against DM 8 as rewritten here.
func TestNacosDMPluginOnJVM(t *testing.T) {
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("no JDK")
	}
	if err := exec.Command(javac, "-version").Run(); err != nil {
		t.Skip("no JDK") // macOS has a stub without one
	}
	dir := t.TempDir()
	src, classes := filepath.Join(dir, "src"), filepath.Join(dir, "classes")
	const tags = "SELECT c.id,c.content,GROUP_CONCAT(DISTINCT d.tag_name SEPARATOR ',') as config_tags FROM (SELECT DISTINCT a.id,a.content FROM config_info a LEFT JOIN config_tags_relation b ON a.id=b.id WHERE  a.tenant_id=?  AND b.tag_name IN (?, ?) ORDER BY a.id LIMIT 0,10) c LEFT JOIN config_tags_relation d ON c.id=d.id GROUP BY c.id,c.content"
	files := map[string]string{
		"com/alibaba/nacos/plugin/datasource/model/MapperResult.java": `package com.alibaba.nacos.plugin.datasource.model;
public class MapperResult { private String sql; public MapperResult(String s) { sql = s; } public String getSql() { return sql; } public void setSql(String s) { sql = s; } }`,
		"com/alibaba/nacos/plugin/datasource/mapper/Mapper.java": `package com.alibaba.nacos.plugin.datasource.mapper;
import com.alibaba.nacos.plugin.datasource.model.MapperResult;
public interface Mapper { String getDataSource(); default String getFunction(String f) { return "other:" + f; } default MapperResult usage(Object c) { return new MapperResult("SELECT ` + "`usage`" + ` FROM t"); } }`,
		"com/alibaba/nacos/plugin/datasource/impl/mysql/TagMapperByMySql.java": `package com.alibaba.nacos.plugin.datasource.impl.mysql;
import com.alibaba.nacos.plugin.datasource.mapper.Mapper; import com.alibaba.nacos.plugin.datasource.model.MapperResult;
public class TagMapperByMySql implements Mapper { public String getDataSource() { return "mysql"; }
 public MapperResult page(Object c) { return new MapperResult("` + tags + `"); }
 public MapperResult plain(Object c) { return new MapperResult("SELECT a.id,a.content,GROUP_CONCAT(b.tag_name SEPARATOR ',') as config_tags FROM (SELECT id,content FROM config_info WHERE tenant_id=? ORDER BY id LIMIT 0,10) a LEFT JOIN config_tags_relation b ON a.id=b.id GROUP BY a.id,a.content"); }
 public String old(long n, String s, int m) { return "SELECT ` + "`" + `" + n + s + m + "` + "`" + `"; } }`,
		"Main.java": `import com.alibaba.nacos.plugin.datasource.mapper.Mapper;
public class Main { public static void main(String[] a) throws Exception { for (Mapper m : java.util.ServiceLoader.load(Mapper.class)) { if (!m.getDataSource().equals("dm")) continue;
 System.out.println(m.getFunction("NOW()") + " " + m.getFunction("X")); System.out.println(m.usage(null).getSql());
 com.alibaba.nacos.plugin.datasource.impl.mysql.TagMapperByMySql t = (com.alibaba.nacos.plugin.datasource.impl.mysql.TagMapperByMySql) m; System.out.println(t.page(null).getSql()); System.out.println(t.plain(null).getSql()); System.out.println(t.old(7L, "x", 8));
 System.out.println(((String[]) m.getClass().getMethod("getPrimaryKeyGeneratedKeys").invoke(m))[0]); } } }`,
	}
	args := []string{"-nowarn", "-encoding", "UTF-8", "-d", classes}
	for name, data := range files {
		file := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, file)
	}
	if err := os.MkdirAll(classes, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(javac, args...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	entries := map[string]string{nacosMapperService: "com.alibaba.nacos.plugin.datasource.impl.mysql.TagMapperByMySql\n"}
	err = filepath.Walk(classes, func(file string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(classes, file)
		entries[filepath.ToSlash(name)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "nacos")
	source := filepath.Join(home, "plugins", "nacos-datasource-plugin-mysql.jar")
	writeJar(t, source, entries)
	if err := ensureNacosDMPlugin(home); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(filepath.Join(filepath.Dir(javac), "java"), "-Xverify:all", "-cp", source+string(os.PathListSeparator)+filepath.Join(home, "plugins", nacosDMPlugin), "Main").Output()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, out)
	}
	want := "CURRENT_TIMESTAMP(3) other:X\nSELECT usage FROM t\n" +
		"SELECT c.id,c.content,(SELECT WM_CONCAT(jp_t.tag_name) FROM config_tags_relation jp_t WHERE jp_t.id=c.id) as config_tags FROM (SELECT a.id,a.content FROM config_info a WHERE EXISTS (SELECT 1 FROM config_tags_relation b WHERE a.id=b.id AND ( a.tenant_id=?  AND b.tag_name IN (?, ?))) ORDER BY a.id LIMIT 0,10) c\n" +
		"SELECT a.id,a.content,(SELECT WM_CONCAT(jp_t.tag_name) FROM config_tags_relation jp_t WHERE jp_t.id=a.id) as config_tags FROM (SELECT id,content FROM config_info WHERE tenant_id=? ORDER BY id LIMIT 0,10) a\n" +
		"SELECT 7x8\nID\n"
	if got := strings.ReplaceAll(string(out), "\r\n", "\n"); got != want {
		t.Errorf("output:\n%s\nwant:\n%s", got, want)
	}
}
