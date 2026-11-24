package agent

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Nacos has no datasource plugin for DM, and the one of nacos-group/nacos-plugin
// is neither released nor compatible with every version. DM understands nearly
// all SQL Nacos writes for MySQL, so the plugin registers Nacos' own MySQL
// mappers once more under the name "dm" and rewrites what DM does not accept.
// The subclasses doing so are generated from the mappers the installed package
// actually has, which keeps them in step with any version since 2.2.

const (
	nacosDMPlugin      = "jarpilot-nacos-dm-datasource.jar"
	nacosDMPackage     = "com/jarpilot/nacos/dm/"
	nacosMapperService = "META-INF/services/com.alibaba.nacos.plugin.datasource.mapper.Mapper"
	nacosDialectSuper  = "com/alibaba/nacos/plugin/datasource/impl/dialect/MysqlDatabaseDialect"
	nacosDialectSPI    = "META-INF/services/com.alibaba.nacos.plugin.datasource.dialect.DatabaseDialect"
	nacosMySQLMappers  = "com/alibaba/nacos/plugin/datasource/impl/mysql/"
	nacosDatasource    = "com/alibaba/nacos/plugin/datasource/"
	nacosMapperResult  = "com/alibaba/nacos/plugin/datasource/model/MapperResult"
	nacosNestedJarMax  = 32 << 20
	nacosClassMax      = 1 << 20
)

// nacosDMRewrites are applied to every statement in this order, as Java regular
// expressions; placeholders keep their number and order.
var nacosDMRewrites = [][2]string{
	{"`", ""},
	// Tags are joined to rows with a CLOB, which DM cannot group by.
	{`(?is)GROUP_CONCAT\((?:DISTINCT )?(\w+)\.tag_name SEPARATOR ','\)(.*)\) (\w+) LEFT JOIN config_tags_relation \1 ON \3\.id=\1\.id GROUP BY .*$`,
		`(SELECT WM_CONCAT(jp_t.tag_name) FROM config_tags_relation jp_t WHERE jp_t.id=$3.id)$2) $3`},
	// Nor can it make them distinct.
	{`(?is)SELECT DISTINCT (a\.id,.*?) FROM config_info a LEFT JOIN config_tags_relation b ON a\.id=b\.id WHERE (.*?) ORDER BY a\.id LIMIT`,
		`SELECT $1 FROM config_info a WHERE EXISTS (SELECT 1 FROM config_tags_relation b WHERE a.id=b.id AND ($2)) ORDER BY a.id LIMIT`},
}

// nacosMySQLSet is what a package contributes to the plugin.
type nacosMySQLSet struct {
	mappers []string
	dialect bool
	classes map[string][]byte // below nacosDatasource
}

// nacosMySQLSource collects the MySQL mappers of a package. They are in plugins/
// since 3.2, and in a JAR inside nacos-server.jar before.
func nacosMySQLSource(home string) nacosMySQLSet {
	set := nacosMySQLSet{classes: map[string][]byte{}}
	seen := map[string]bool{}
	inspect := func(files []*zip.File) {
		for _, entry := range files {
			if entry.Name == nacosMapperService {
				for _, name := range serviceEntries(entry) {
					if name = strings.ReplaceAll(name, ".", "/"); strings.HasPrefix(name, nacosMySQLMappers) && !seen[name] {
						seen[name] = true
						set.mappers = append(set.mappers, name)
					}
				}
			}
			name := strings.TrimSuffix(entry.Name, ".class")
			if name == entry.Name || !strings.HasPrefix(name, nacosDatasource) || entry.UncompressedSize64 > nacosClassMax {
				continue
			}
			set.dialect = set.dialect || name == nacosDialectSuper
			if data, err := readZipEntry(entry, nacosClassMax); err == nil {
				set.classes[name] = data
			}
		}
	}
	jars, _ := filepath.Glob(filepath.Join(home, "plugins", "*.jar"))
	for i, jar := range jars {
		if i >= nacosJarScanLimit {
			break
		}
		if archive, err := zip.OpenReader(jar); err == nil {
			inspect(archive.File)
			archive.Close()
		}
	}
	if archive, err := zip.OpenReader(filepath.Join(home, "target", "nacos-server.jar")); err == nil {
		for _, entry := range archive.File {
			if name := path.Base(entry.Name); !strings.HasPrefix(name, "nacos-datasource-plugin") || !strings.HasSuffix(name, ".jar") || entry.UncompressedSize64 > nacosNestedJarMax {
				continue
			}
			if data, err := readZipEntry(entry, nacosNestedJarMax); err == nil {
				if nested, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err == nil {
					inspect(nested.File)
				}
			}
		}
		archive.Close()
	}
	sort.Strings(set.mappers)
	return set
}

func readZipEntry(entry *zip.File, limit int64) ([]byte, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(io.LimitReader(reader, limit))
}

func serviceEntries(entry *zip.File) []string {
	data, err := readZipEntry(entry, 1<<16)
	if err != nil {
		return nil
	}
	var names []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line, _, _ := strings.Cut(scanner.Text(), "#")
		if line = strings.TrimSpace(line); line != "" {
			names = append(names, line)
		}
	}
	return names
}

// buildNacosDMPlugin returns the plugin JAR for the package at home. The bytes
// depend on nothing but the list of mappers.
func buildNacosDMPlugin(home string) ([]byte, error) {
	set := nacosMySQLSource(home)
	if len(set.mappers) == 0 {
		return nil, fmt.Errorf("没有找到 Nacos 的 MySQL 数据源映射，无法生成达梦插件（需 Nacos 2.2 或更新）")
	}
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	add := func(name string, data []byte) error {
		w, err := archive.Create(name)
		if err == nil {
			_, err = w.Write(data)
		}
		return err
	}
	var services strings.Builder
	for _, super := range set.mappers {
		name := nacosDMPackage + "Dm" + path.Base(super)
		methods, err := set.statementMethods(super)
		if err != nil {
			return nil, err
		}
		if err := add(name+".class", nacosDMClass(name, super, "getDataSource", "getPrimaryKeyGeneratedKeys", methods)); err != nil {
			return nil, err
		}
		services.WriteString(strings.ReplaceAll(name, "/", ".") + "\n")
	}
	if err := add(nacosMapperService, []byte(services.String())); err != nil {
		return nil, err
	}
	if set.dialect {
		name := nacosDMPackage + "DmDatabaseDialect"
		if err := add(name+".class", nacosDMClass(name, nacosDialectSuper, "getType", "getReturnPrimaryKeys", nil)); err != nil {
			return nil, err
		}
		if err := add(nacosDialectSPI, []byte(strings.ReplaceAll(name, "/", ".")+"\n")); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ensureNacosDMPlugin installs the plugin unless another DM plugin is present.
func ensureNacosDMPlugin(home string) error {
	if nacosHasPlugin(home, "dm", nacosDMPlugin) {
		return nil
	}
	data, err := buildNacosDMPlugin(home)
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "plugins")
	target := filepath.Join(dir, nacosDMPlugin)
	if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, data) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return fmt.Errorf("写入达梦数据源插件失败（Nacos 运行时请先停止）: %w", err)
	}
	return nil
}

// ---- class files ----

type javaMethod struct{ name, descriptor string }

// statementMethods lists the public methods a mapper has or inherits that return
// a statement: a MapperResult, or the bare SQL in releases before 2.3.
func (s nacosMySQLSet) statementMethods(class string) ([]javaMethod, error) {
	var methods []javaMethod
	seen := map[javaMethod]bool{}
	visited := map[string]bool{}
	var walk func(string) error
	walk = func(name string) error {
		data, ok := s.classes[name]
		if !ok || visited[name] { // java/lang/Object
			return nil
		}
		visited[name] = true
		parsed, err := parseJavaClass(data)
		if err != nil {
			return fmt.Errorf("无法读取 %s: %w", name, err)
		}
		for _, m := range parsed.methods {
			// The nearest declaration decides, so remember it either way.
			if seen[m.javaMethod] {
				continue
			}
			seen[m.javaMethod] = true
			const public, excluded = 0x0001, 0x0008 | 0x0010 | 0x0040 | 0x0400 | 0x1000 // static, final, bridge, abstract, synthetic
			if m.access&public == 0 || m.access&excluded != 0 {
				continue
			}
			_, result, _ := strings.Cut(m.descriptor, ")")
			takesContext := result == "L"+nacosMapperResult+";"
			if takesContext || result == "Ljava/lang/String;" && !strings.HasPrefix(m.name, "get") && m.name != "toString" {
				methods = append(methods, m.javaMethod)
			}
		}
		if err := walk(parsed.super); err != nil {
			return err
		}
		for _, name := range parsed.interfaces {
			if err := walk(name); err != nil {
				return err
			}
		}
		return nil
	}
	err := walk(class)
	sort.Slice(methods, func(i, j int) bool {
		return methods[i].name+methods[i].descriptor < methods[j].name+methods[j].descriptor
	})
	return methods, err
}

type parsedClass struct {
	super      string
	interfaces []string
	methods    []struct {
		javaMethod
		access uint16
	}
}

// parseJavaClass reads the names in a class file; bodies are skipped.
func parseJavaClass(data []byte) (class parsedClass, err error) {
	r := bytes.NewReader(data)
	u1 := func() uint8 {
		v, e := r.ReadByte()
		if e != nil {
			err = e
		}
		return v
	}
	u2 := func() uint16 { return uint16(u1())<<8 | uint16(u1()) }
	u4 := func() uint32 { return uint32(u2())<<16 | uint32(u2()) }
	skip := func(n int64) {
		if n > int64(r.Len()) {
			err = io.ErrUnexpectedEOF
			n = int64(r.Len())
		}
		_, _ = r.Seek(n, io.SeekCurrent)
	}
	if u4() != 0xcafebabe {
		return class, fmt.Errorf("不是 class 文件")
	}
	u4()
	count := int(u2())
	text := make([]string, count+1)
	ref := make([]uint16, count+1)
	for i := 1; i < count && err == nil; i++ {
		switch tag := u1(); tag {
		case 1:
			value := make([]byte, u2())
			if _, e := io.ReadFull(r, value); e != nil {
				err = e
			}
			text[i] = string(value)
		case 7, 8, 16, 19, 20:
			ref[i] = u2()
		case 3, 4, 9, 10, 11, 12, 17, 18:
			skip(4)
		case 15:
			skip(3)
		case 5, 6:
			skip(8)
			i++
		default:
			return class, fmt.Errorf("未知常量 %d", tag)
		}
	}
	at := func(i uint16) string {
		if int(i) < count {
			return text[i]
		}
		return ""
	}
	className := func(i uint16) string {
		if int(i) < count {
			return at(ref[i])
		}
		return ""
	}
	attributes := func() {
		for n := u2(); n > 0 && err == nil; n-- {
			u2()
			skip(int64(u4()))
		}
	}
	u4()
	class.super = className(u2())
	for n := u2(); n > 0 && err == nil; n-- {
		class.interfaces = append(class.interfaces, className(u2()))
	}
	for n := u2(); n > 0 && err == nil; n-- { // fields
		skip(6)
		attributes()
	}
	for n := u2(); n > 0 && err == nil; n-- {
		access, name, descriptor := u2(), at(u2()), at(u2())
		attributes()
		class.methods = append(class.methods, struct {
			javaMethod
			access uint16
		}{javaMethod{name, descriptor}, access})
	}
	return class, err
}

// javaClass writes the constant pool of a class file, sharing equal entries.
type javaClass struct {
	pool  bytes.Buffer
	count uint16
	index map[string]uint16
}

func (c *javaClass) entry(key string, data ...any) uint16 {
	if at, ok := c.index[key]; ok {
		return at
	}
	for _, value := range data {
		if text, ok := value.(string); ok {
			c.pool.WriteString(text)
			continue
		}
		_ = binary.Write(&c.pool, binary.BigEndian, value)
	}
	c.count++
	c.index[key] = c.count
	return c.count
}

func (c *javaClass) utf8(text string) uint16 {
	return c.entry("u"+text, byte(1), uint16(len(text)), text)
}

func (c *javaClass) class(name string) uint16 {
	at := c.utf8(name)
	return c.entry("c"+name, byte(7), at)
}

func (c *javaClass) text(value string) uint16 {
	at := c.utf8(value)
	return c.entry("s"+value, byte(8), at)
}

func (c *javaClass) method(class, name, descriptor string) uint16 {
	owner, n, d := c.class(class), c.utf8(name), c.utf8(descriptor)
	signature := c.entry("n"+name+descriptor, byte(12), n, d)
	return c.entry("m"+class+name+descriptor, byte(10), owner, signature)
}

func high(v uint16) byte { return byte(v >> 8) }
func low(v uint16) byte  { return byte(v) }

// javaLoads returns the code pushing the parameters of an instance method, and
// the number of local variables they take.
func javaLoads(descriptor string) (code []byte, locals uint16) {
	locals = 1
	for i := 1; i < len(descriptor) && descriptor[i] != ')'; i++ {
		load, size := byte(0x19), uint16(1) // aload
		switch descriptor[i] {
		case 'J':
			load, size = 0x16, 2
		case 'D':
			load, size = 0x18, 2
		case 'F':
			load = 0x17
		case 'B', 'C', 'I', 'S', 'Z':
			load = 0x15
		case '[':
			for descriptor[i] == '[' {
				i++
			}
			if descriptor[i] == 'L' {
				i += strings.IndexByte(descriptor[i:], ';')
			}
		case 'L':
			i += strings.IndexByte(descriptor[i:], ';')
		}
		code = append(code, load, byte(locals))
		locals += size
	}
	return code, locals
}

// nacosDMClass generates, for class file version 49 (which needs no stack maps
// and loads on every JVM since 5):
//
//	public class name extends super {
//	    public String <typeMethod>()  { return "dm"; }
//	    public String[] <keysMethod>() { return new String[] {"ID"}; }
//	    public String getFunction(String f) {
//	        return "NOW()".equals(f) ? "CURRENT_TIMESTAMP(3)" : super.getFunction(f);
//	    }
//	    public MapperResult m(...) {
//	        MapperResult r = super.m(...);
//	        r.setSql(r.getSql().replaceAll(...)...);
//	        return r;
//	    }
//	    public String m(...) { return super.m(...).replaceAll(...)...; }
//	}
func nacosDMClass(name, super, typeMethod, keysMethod string, statements []javaMethod) []byte {
	const (
		str      = "java/lang/String"
		toString = "()Ljava/lang/String;"
	)
	c := &javaClass{index: map[string]uint16{}}
	self, parent := c.class(name), c.class(super)
	codeName := c.utf8("Code")
	var methods bytes.Buffer
	count := uint16(0)
	put := func(values ...any) {
		for _, value := range values {
			_ = binary.Write(&methods, binary.BigEndian, value)
		}
	}
	add := func(method, descriptor string, stack, locals uint16, code ...byte) {
		put(uint16(1), c.utf8(method), c.utf8(descriptor), uint16(1))
		put(codeName, uint32(12+len(code)), stack, locals, uint32(len(code)), code, uint16(0), uint16(0))
		count++
	}
	init := c.method(super, "<init>", "()V")
	add("<init>", "()V", 1, 1, 0x2a, 0xb7, high(init), low(init), 0xb1)
	kind := c.text("dm")
	add(typeMethod, toString, 1, 1, 0x13, high(kind), low(kind), 0xb0)
	array, key := c.class(str), c.text("ID")
	add(keysMethod, "()[Ljava/lang/String;", 4, 1, 0x04, 0xbd, high(array), low(array), 0x59, 0x03, 0x13, high(key), low(key), 0x53, 0xb0)
	now, current := c.text("NOW()"), c.text("CURRENT_TIMESTAMP(3)")
	equals := c.method(str, "equals", "(Ljava/lang/Object;)Z")
	fallback := c.method(super, "getFunction", "(Ljava/lang/String;)Ljava/lang/String;")
	add("getFunction", "(Ljava/lang/String;)Ljava/lang/String;", 2, 2,
		0x13, high(now), low(now), // ldc_w "NOW()"
		0x2b,                            // aload_1
		0xb6, high(equals), low(equals), // invokevirtual equals
		0x99, 0x00, 0x07, // ifeq +7
		0x13, high(current), low(current), 0xb0, // return the DM function
		0x2a, 0x2b, 0xb7, high(fallback), low(fallback), 0xb0)
	for _, m := range statements {
		loads, locals := javaLoads(m.descriptor)
		target := c.method(super, m.name, m.descriptor)
		code := append([]byte{0x2a}, loads...)
		code = append(code, 0xb7, high(target), low(target)) // super.m(...)
		result := strings.HasSuffix(m.descriptor, ")L"+nacosMapperResult+";")
		if result {
			get := c.method(nacosMapperResult, "getSql", toString)
			code = append(code, 0x59, 0x59, 0xb6, high(get), low(get)) // dup, dup, getSql
		}
		replace := c.method(str, "replaceAll", "(Ljava/lang/String;Ljava/lang/String;)Ljava/lang/String;")
		for _, rewrite := range nacosDMRewrites {
			from, to := c.text(rewrite[0]), c.text(rewrite[1])
			code = append(code, 0x13, high(from), low(from), 0x13, high(to), low(to), 0xb6, high(replace), low(replace))
		}
		if result {
			set := c.method(nacosMapperResult, "setSql", "(Ljava/lang/String;)V")
			code = append(code, 0xb6, high(set), low(set))
		}
		stack := locals
		if stack < 5 {
			stack = 5
		}
		add(m.name, m.descriptor, stack, locals, append(code, 0xb0)...)
	}
	var out bytes.Buffer
	write := func(values ...any) {
		for _, value := range values {
			_ = binary.Write(&out, binary.BigEndian, value)
		}
	}
	write(uint32(0xcafebabe), uint16(0), uint16(49), c.count+1)
	out.Write(c.pool.Bytes())
	write(uint16(0x21), self, parent, uint16(0), uint16(0), count)
	out.Write(methods.Bytes())
	write(uint16(0))
	return out.Bytes()
}
