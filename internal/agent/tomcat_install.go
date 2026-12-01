package agent

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"jarpilot/internal/proto"
)

// tomcatSamples are the web applications the official package ships besides
// ROOT. They serve documentation and examples, and the managers are admin
// consoles; a production Tomcat runs without them.
var tomcatSamples = []string{"docs", "examples", "host-manager", "manager"}

// TomcatInstall extracts an official Apache Tomcat package into
// apps/<name>/tomcat, sets its HTTP port, turns off its shutdown port and
// registers "catalina run" with the supervisor.
//
// The shutdown port is turned off because the Agent stops Tomcat itself, and
// every Tomcat on a machine would otherwise want 8005: a second one stops at
// start-up when it cannot listen there.
func (c *Connector) TomcatInstall(p proto.TomcatInstallPayload, downloaders ...fileDownloader) (map[string]any, error) {
	if len(p.Name) > 128 || !nameRe.MatchString(p.Name) {
		return nil, fmt.Errorf("Tomcat 服务名无效")
	}
	if p.Format != "zip" && p.Format != "tgz" {
		return nil, fmt.Errorf("Tomcat 安装包仅支持 zip / tar.gz")
	}
	if p.Port == 0 {
		p.Port = 8080
	}
	if p.Port < 1 || p.Port > 65535 {
		return nil, fmt.Errorf("Tomcat 端口应为 1–65535")
	}
	if err := c.tomcatJava(p.JavaHome); err != nil {
		return nil, err
	}
	if _, err := c.mgr.Get(p.Name); err == nil {
		return nil, fmt.Errorf("服务 %q 已存在", p.Name)
	}
	apps := c.paths.AppsDir()
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return nil, err
	}
	serviceDir := filepath.Join(apps, p.Name)
	if _, err := os.Lstat(serviceDir); err == nil {
		return nil, fmt.Errorf("安装目录 %s 已存在，请选择其它服务名", serviceDir)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	staging, err := os.MkdirTemp(apps, ".tomcat-install-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	archive := filepath.Join(staging, "package")
	if err := c.downloadPayload(p.FileID, archive, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}
	root := filepath.Join(staging, "tomcat")
	if p.Format == "zip" {
		_, err = extractZip(archive, root, true)
	} else {
		err = extractTarGz(archive, root)
	}
	if err != nil {
		return nil, fmt.Errorf("解压 Tomcat 安装包失败: %w", err)
	}
	root = tomcatHome(root)
	for _, required := range []string{"bin/bootstrap.jar", "conf/server.xml", "bin/" + tomcatScript()} {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(required)))
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("安装包缺少 %s，请上传 Apache Tomcat 官方发行包（apache-tomcat-版本.zip 或 .tar.gz，不是 -src 源码包）", required)
		}
	}
	if err := fixTomcatScripts(filepath.Join(root, "bin")); err != nil {
		return nil, err
	}
	if err := setTomcatPorts(filepath.Join(root, "conf", "server.xml"), p.Port); err != nil {
		return nil, err
	}
	removed := []string{}
	if p.RemoveSamples {
		for _, app := range tomcatSamples {
			dir := filepath.Join(root, "webapps", app)
			if _, err := os.Lstat(dir); err == nil {
				if err := os.RemoveAll(dir); err != nil {
					return nil, err
				}
				removed = append(removed, app)
			}
		}
	}
	// The official zip keeps logs, temp and work as empty folders, which
	// copying or some unpackers drop; Tomcat cannot start without them.
	for _, dir := range []string{"logs", "temp", "work", "webapps"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			return nil, err
		}
	}
	home := filepath.Join(serviceDir, "tomcat")
	spec := tomcatServiceSpec(p, home)
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if err := os.Mkdir(serviceDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 Tomcat 安装目录失败: %w", err)
	}
	if err := os.Rename(root, home); err != nil {
		_ = os.Remove(serviceDir)
		return nil, fmt.Errorf("安装 Tomcat 失败: %w", err)
	}
	if err := c.mgr.Add(spec); err != nil {
		_ = os.RemoveAll(serviceDir)
		return nil, err
	}
	result := map[string]any{"result": "installed", "path": home, "name": p.Name, "port": p.Port, "removed_samples": removed, "started": false}
	if p.Start {
		if err := c.mgr.StartWithDependencies(p.Name); err != nil {
			result["start_error"] = err.Error()
		} else {
			result["started"] = true
		}
	}
	return result, nil
}

// tomcatHome finds CATALINA_HOME in an extracted package. The outer folder
// of the official package is already gone; a package put together with the
// applications may keep Tomcat one folder down beside other files (a readme,
// scripts), so look there for the one folder holding bin/bootstrap.jar and
// conf/server.xml.
func tomcatHome(root string) string {
	isHome := func(dir string) bool {
		for _, name := range []string{"bin/bootstrap.jar", "conf/server.xml"} {
			if fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); err != nil || !fi.Mode().IsRegular() {
				return false
			}
		}
		return true
	}
	if isHome(root) {
		return root
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return root
	}
	found := ""
	for _, entry := range entries {
		if entry.IsDir() && isHome(filepath.Join(root, entry.Name())) {
			if found != "" {
				return root
			}
			found = filepath.Join(root, entry.Name())
		}
	}
	if found == "" {
		return root
	}
	return found
}

func tomcatScript() string {
	if runtime.GOOS == "windows" {
		return "catalina.bat"
	}
	return "catalina.sh"
}

func tomcatServiceSpec(p proto.TomcatInstallPayload, home string) *ServiceSpec {
	env := map[string]string{"CATALINA_HOME": home}
	if p.JavaHome != "" {
		env["JAVA_HOME"] = p.JavaHome
	}
	if opts := strings.TrimSpace(p.JvmOpts); opts != "" {
		env["CATALINA_OPTS"] = opts
	}
	return &ServiceSpec{
		Name: p.Name, Kind: "tomcat", Label: "Tomcat",
		Exec: []string{filepath.Join(home, "bin", tomcatScript()), "run"}, WorkDir: home, Env: env,
		WebDirs: []string{filepath.Join(home, "webapps")}, AutoStart: p.AutoStart,
		Restart:     RestartPolicy{Enabled: true, MaxRetries: 10, BackoffSeconds: 5},
		HealthCheck: &HealthCheck{Type: "tcp", Target: strconv.Itoa(p.Port), StartupGraceSeconds: 60},
	}
}

// tomcatJava checks that catalina will find a Java: the chosen JDK, or
// JAVA_HOME / JRE_HOME from the machine environment or the Agent's own, or
// (outside Windows, where catalina.sh falls back to it) java on the PATH.
func (c *Connector) tomcatJava(javaHome string) error {
	if javaHome != "" {
		if !filepath.IsAbs(javaHome) {
			return fmt.Errorf("JDK 目录必须是绝对路径")
		}
		if fi, err := os.Stat(jdkJavaPath(javaHome)); err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("所选 JDK 缺少 bin/java，请检查路径")
		}
		return nil
	}
	if env, err := readMachineEnv(c.paths); err == nil && (env.Values["JAVA_HOME"] != "" || env.Values["JRE_HOME"] != "") {
		return nil
	}
	if os.Getenv("JAVA_HOME") != "" || os.Getenv("JRE_HOME") != "" {
		return nil
	}
	if runtime.GOOS != "windows" {
		if _, err := exec.LookPath("java"); err == nil {
			return nil
		}
	}
	return fmt.Errorf("这台机器上找不到 Java：请选择 JDK，或在“机器环境变量”里设置 JAVA_HOME")
}

// fixTomcatScripts makes the scripts of this platform runnable. The official
// zip stores the .sh files without the executable bit, so catalina.sh would
// not start on Linux. Both official packages already have Unix line endings
// in .sh and Windows ones in .bat; a package repacked elsewhere may not, and
// "/bin/sh^M: bad interpreter" or a broken .bat would follow.
func fixTomcatScripts(bin string) error {
	entries, err := os.ReadDir(bin)
	if err != nil {
		return err
	}
	windows := runtime.GOOS == "windows"
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || windows && !strings.HasSuffix(name, ".bat") || !windows && !strings.HasSuffix(name, ".sh") {
			continue
		}
		path := filepath.Join(bin, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fixed := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		if windows {
			fixed = bytes.ReplaceAll(fixed, []byte("\n"), []byte("\r\n"))
		}
		mode := os.FileMode(0o644)
		if !windows {
			mode = 0o755
		}
		if !bytes.Equal(fixed, data) {
			if err := os.WriteFile(path, fixed, mode); err != nil {
				return err
			}
		}
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
	}
	return nil
}

var (
	xmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	tomcatTagRe  = regexp.MustCompile(`(?s)<(Server|Connector)\b[^>]*>`)
	xmlAttrRe    = regexp.MustCompile(`([A-Za-z_:][-\w:.]*)\s*=\s*("[^"]*"|'[^']*')`)
)

// setTomcatPorts sets the port of the first plain HTTP/1.1 connector (AJP
// and SSL connectors are left alone) in server.xml and turns the shutdown port off (-1). Connectors inside
// comments, as the official file has several, are left alone.
func setTomcatPorts(path string, port int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(data)
	comments := xmlCommentRe.FindAllStringIndex(text, -1)
	commented := func(at int) bool {
		for _, c := range comments {
			if at >= c[0] && at < c[1] {
				return true
			}
		}
		return false
	}
	type edit struct {
		start, end int
		value      string
	}
	var edits []edit
	server, connector := false, false
	for _, tag := range tomcatTagRe.FindAllStringSubmatchIndex(text, -1) {
		if commented(tag[0]) {
			continue
		}
		element := text[tag[2]:tag[3]]
		attrs := map[string][2]int{}
		values := map[string]string{}
		for _, attr := range xmlAttrRe.FindAllStringSubmatchIndex(text[tag[0]:tag[1]], -1) {
			name := text[tag[0]+attr[2] : tag[0]+attr[3]]
			attrs[name] = [2]int{tag[0] + attr[4] + 1, tag[0] + attr[5] - 1}
			values[name] = text[tag[0]+attr[4]+1 : tag[0]+attr[5]-1]
		}
		at, hasPort := attrs["port"]
		switch {
		case element == "Server" && !server:
			server = true
			if hasPort {
				edits = append(edits, edit{at[0], at[1], "-1"})
			}
		case element == "Connector" && !connector && hasPort:
			protocol := strings.ToUpper(values["protocol"])
			if strings.EqualFold(values["SSLEnabled"], "true") {
				continue
			}
			if protocol == "" || strings.Contains(protocol, "HTTP/1.1") || strings.Contains(protocol, "HTTP11") {
				connector = true
				edits = append(edits, edit{at[0], at[1], strconv.Itoa(port)})
			}
		}
	}
	if !connector {
		return fmt.Errorf("conf/server.xml 里没有找到 HTTP 连接器（<Connector port=… protocol=\"HTTP/1.1\">），无法设置端口")
	}
	for i := len(edits) - 1; i >= 0; i-- {
		text = text[:edits[i].start] + edits[i].value + text[edits[i].end:]
	}
	return os.WriteFile(path, []byte(text), 0o644)
}
