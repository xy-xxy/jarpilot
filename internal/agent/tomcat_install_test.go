package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// The parts of the official Tomcat 9 conf/server.xml that matter here: the
// shutdown port, the HTTP connector, and the connectors the file ships
// commented out (executor, SSL and AJP).
const officialServerXML = `<?xml version="1.0" encoding="UTF-8"?>
<!-- Note:  A "Server" is not itself a "Container", so you may not
     define subcomponents such as "Valves" at this level.
 -->
<Server port="8005" shutdown="SHUTDOWN">
  <Listener className="org.apache.catalina.startup.VersionLoggerListener" />
  <Service name="Catalina">
    <!--
    <Executor name="tomcatThreadPool" namePrefix="catalina-exec-"
        maxThreads="150" minSpareThreads="4"/>
    -->
    <!--
    <Connector executor="tomcatThreadPool"
               port="8080" protocol="HTTP/1.1"
               connectionTimeout="20000"
               redirectPort="8443" />
    -->
    <Connector port="8080" protocol="HTTP/1.1"
               connectionTimeout="20000"
               redirectPort="8443"
               maxParameterCount="1000"
               />
    <!--
    <Connector port="8443" protocol="org.apache.coyote.http11.Http11NioProtocol"
               maxThreads="150" SSLEnabled="true"
               maxParameterCount="1000"
               >
    </Connector>
    -->
    <!--
    <Connector protocol="AJP/1.3"
               address="::1"
               port="8009"
               redirectPort="8443"
               maxParameterCount="1000"
               />
    -->
    <Engine name="Catalina" defaultHost="localhost">
      <Host name="localhost"  appBase="webapps" unpackWARs="true" autoDeploy="true">
      </Host>
    </Engine>
  </Service>
</Server>
`

func tomcatPackage(top string, omit ...string) map[string]string {
	entries := map[string]string{
		top + "/bin/bootstrap.jar":              "jar",
		top + "/bin/catalina.sh":                "#!/bin/sh\r\necho catalina\r\n",
		top + "/bin/setclasspath.sh":            "#!/bin/sh\r\n",
		top + "/bin/catalina.bat":               "@echo off\necho catalina\n",
		top + "/conf/server.xml":                officialServerXML,
		top + "/webapps/ROOT/index.jsp":         "root",
		top + "/webapps/docs/index.html":        "docs",
		top + "/webapps/examples/index.html":    "examples",
		top + "/webapps/manager/index.jsp":      "manager",
		top + "/webapps/host-manager/index.jsp": "host-manager",
	}
	for _, name := range omit {
		delete(entries, top+"/"+name)
	}
	return entries
}

func tomcatTestConnector(t *testing.T) (*Connector, *Manager, Paths) {
	t.Helper()
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{}
	mgr := NewManager(cfg, paths)
	connector, err := NewConnector(cfg, mgr, paths)
	if err != nil {
		t.Fatal(err)
	}
	return connector, mgr, paths
}

func fakeJDK(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(jdkJavaPath(home)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jdkJavaPath(home), []byte("java"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}

func serveArchive(archive string) fileDownloader {
	return func(_, dst, _ string, _ int64, _ string) error {
		data, err := os.ReadFile(archive)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o600)
	}
}

// The official zip and tar.gz both deploy: the outer apache-tomcat-<version>
// folder is dropped, the HTTP port set, the shutdown port turned off, the
// sample applications removed, the scripts made runnable, and "catalina run"
// registered as a Tomcat service whose webapps take WAR uploads.
func TestTomcatInstallDeploysOfficialPackage(t *testing.T) {
	for _, format := range []string{"zip", "tgz"} {
		t.Run(format, func(t *testing.T) {
			connector, mgr, paths := tomcatTestConnector(t)
			entries := tomcatPackage("apache-tomcat-9.0.98")
			archive := nacosArchive(t, entries)
			if format == "tgz" {
				archive = nacosTarArchive(t, entries)
			}
			jdk := fakeJDK(t)
			p := proto.TomcatInstallPayload{Name: "shop", Format: format, Port: 9080, JavaHome: jdk, JvmOpts: "-Xms256m -Xmx1g", RemoveSamples: true, AutoStart: true, TransferID: "test"}
			result, err := connector.TomcatInstall(p, serveArchive(archive))
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(paths.AppsDir(), "shop", "tomcat")
			if result["path"] != home || result["started"] != false {
				t.Fatalf("result: %+v", result)
			}
			sup, err := mgr.Get("shop")
			if err != nil {
				t.Fatal(err)
			}
			spec := sup.Spec()
			script := filepath.Join(home, "bin", tomcatScript())
			if spec.Kind != "tomcat" || len(spec.Exec) != 2 || spec.Exec[0] != script || spec.Exec[1] != "run" || spec.WorkDir != home || !spec.AutoStart {
				t.Fatalf("spec: %+v", spec)
			}
			if spec.Env["CATALINA_HOME"] != home || spec.Env["JAVA_HOME"] != jdk || spec.Env["CATALINA_OPTS"] != "-Xms256m -Xmx1g" {
				t.Fatalf("env: %+v", spec.Env)
			}
			if len(spec.WebDirs) != 1 || spec.WebDirs[0] != filepath.Join(home, "webapps") || spec.HealthCheck == nil || spec.HealthCheck.Target != "9080" {
				t.Fatalf("web dirs or health check: %+v %+v", spec.WebDirs, spec.HealthCheck)
			}
			xml, err := os.ReadFile(filepath.Join(home, "conf", "server.xml"))
			if err != nil {
				t.Fatal(err)
			}
			text := string(xml)
			for _, want := range []string{`<Server port="-1" shutdown="SHUTDOWN">`, "<Connector port=\"9080\" protocol=\"HTTP/1.1\"\n", `port="8443" protocol="org.apache.coyote.http11.Http11NioProtocol"`, "<Connector executor=\"tomcatThreadPool\"\n               port=\"8080\"", `port="8009"`} {
				if !strings.Contains(text, want) {
					t.Fatalf("server.xml lacks %q:\n%s", want, text)
				}
			}
			for _, app := range tomcatSamples {
				if _, err := os.Stat(filepath.Join(home, "webapps", app)); !os.IsNotExist(err) {
					t.Fatalf("sample %s kept", app)
				}
			}
			if _, err := os.Stat(filepath.Join(home, "webapps", "ROOT", "index.jsp")); err != nil {
				t.Fatal("ROOT removed")
			}
			for _, dir := range []string{"logs", "temp", "work"} {
				if fi, err := os.Stat(filepath.Join(home, dir)); err != nil || !fi.IsDir() {
					t.Fatalf("%s missing", dir)
				}
			}
			data, err := os.ReadFile(script)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS == "windows" {
				if !strings.Contains(string(data), "\r\n") {
					t.Fatalf("catalina.bat keeps Unix line endings: %q", data)
				}
			} else {
				fi, _ := os.Stat(script)
				if strings.Contains(string(data), "\r") || fi.Mode()&0o111 == 0 {
					t.Fatalf("catalina.sh not runnable: %q %v", data, fi.Mode())
				}
			}
			if entries, _ := os.ReadDir(paths.AppsDir()); len(entries) != 1 {
				t.Fatalf("staging left behind: %v", entries)
			}
			if _, err := connector.TomcatInstall(p, serveArchive(archive)); err == nil {
				t.Fatal("a second install replaced the service")
			}
		})
	}
}

// A package put together with the applications may keep Tomcat one folder
// down beside other files; that folder is installed, the rest left out.
func TestTomcatInstallFindsTomcatInsideABundle(t *testing.T) {
	connector, _, paths := tomcatTestConnector(t)
	entries := tomcatPackage("bundle/apache-tomcat-8.5.90")
	entries["bundle/README.txt"] = "how to run"
	entries["bundle/apache-tomcat-8.5.90/webapps/shop.war"] = "war"
	archive := nacosArchive(t, entries)
	if _, err := connector.TomcatInstall(proto.TomcatInstallPayload{Name: "bundle", Format: "zip", Port: 8080, JavaHome: fakeJDK(t), TransferID: "test"}, serveArchive(archive)); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(paths.AppsDir(), "bundle", "tomcat")
	for _, name := range []string{"bin/bootstrap.jar", "webapps/shop.war"} {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(name))); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "README.txt")); !os.IsNotExist(err) {
		t.Fatal("files beside Tomcat were installed into it")
	}
	// Two Tomcats side by side: which one is meant is not guessed.
	two := tomcatPackage("pair/a")
	for name, data := range tomcatPackage("pair/b") {
		two[name] = data
	}
	if _, err := connector.TomcatInstall(proto.TomcatInstallPayload{Name: "pair", Format: "zip", Port: 8080, JavaHome: fakeJDK(t), TransferID: "test"}, serveArchive(nacosArchive(t, two))); err == nil {
		t.Fatal("picked one of two Tomcats")
	}
}

// Samples are kept unless asked otherwise.
func TestTomcatInstallKeepsSamplesByDefault(t *testing.T) {
	connector, _, paths := tomcatTestConnector(t)
	archive := nacosArchive(t, tomcatPackage("apache-tomcat-10.1.34"))
	p := proto.TomcatInstallPayload{Name: "plain", Format: "zip", Port: 8080, JavaHome: fakeJDK(t), TransferID: "test"}
	if _, err := connector.TomcatInstall(p, serveArchive(archive)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(paths.AppsDir(), "plain", "tomcat", "webapps", "manager", "index.jsp")); err != nil {
		t.Fatal("samples removed without asking")
	}
}

// Something other than a Tomcat binary package, or no Java to run it, is
// refused before anything is registered or left in the apps folder.
func TestTomcatInstallRefusesWithoutLeftovers(t *testing.T) {
	connector, mgr, paths := tomcatTestConnector(t)
	jdk := fakeJDK(t)
	for name, archive := range map[string]string{
		"source": nacosArchive(t, tomcatPackage("apache-tomcat-9.0.98-src", "bin/bootstrap.jar")),
		"noconf": nacosArchive(t, tomcatPackage("apache-tomcat-9.0.98", "conf/server.xml")),
	} {
		_, err := connector.TomcatInstall(proto.TomcatInstallPayload{Name: name, Format: "zip", Port: 8080, JavaHome: jdk, TransferID: "test"}, serveArchive(archive))
		if err == nil || !strings.Contains(err.Error(), "Apache Tomcat 官方发行包") {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := mgr.Get(name); err == nil {
			t.Fatalf("%s registered", name)
		}
	}
	if entries, _ := os.ReadDir(paths.AppsDir()); len(entries) != 0 {
		t.Fatalf("left in apps: %v", entries)
	}
	t.Setenv("JAVA_HOME", "")
	t.Setenv("JRE_HOME", "")
	t.Setenv("PATH", t.TempDir())
	archive := nacosArchive(t, tomcatPackage("apache-tomcat-9.0.98"))
	if _, err := connector.TomcatInstall(proto.TomcatInstallPayload{Name: "nojava", Format: "zip", Port: 8080, TransferID: "test"}, serveArchive(archive)); err == nil || !strings.Contains(err.Error(), "找不到 Java") {
		t.Fatalf("installed without Java: %v", err)
	}
	if _, err := writeMachineEnv(paths, map[string]string{"JAVA_HOME": jdk}); err != nil {
		t.Fatal(err)
	}
	if _, err := connector.TomcatInstall(proto.TomcatInstallPayload{Name: "machinejava", Format: "zip", Port: 8080, TransferID: "test"}, serveArchive(archive)); err != nil {
		t.Fatalf("machine JAVA_HOME not used: %v", err)
	}
}

// Other server.xml layouts: a connector naming the NIO class, and a file
// without an HTTP connector.
func TestSetTomcatPorts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.xml")
	write := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`<Server port='8005' shutdown='SHUTDOWN'><Service><Connector protocol="AJP/1.3" port="8009"/><Connector port='8080' protocol='org.apache.coyote.http11.Http11NioProtocol'/></Service></Server>`)
	if err := setTomcatPorts(path, 18080); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != `<Server port='-1' shutdown='SHUTDOWN'><Service><Connector protocol="AJP/1.3" port="8009"/><Connector port='18080' protocol='org.apache.coyote.http11.Http11NioProtocol'/></Service></Server>` {
		t.Fatalf("got %s", data)
	}
	// An SSL connector in use is not the plain HTTP one.
	write(`<Server port="8005"><Service><Connector port="8443" protocol="HTTP/1.1" SSLEnabled="true"/><Connector port="8080"/></Service></Server>`)
	if err := setTomcatPorts(path, 18080); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != `<Server port="-1"><Service><Connector port="8443" protocol="HTTP/1.1" SSLEnabled="true"/><Connector port="18080"/></Service></Server>` {
		t.Fatalf("got %s", data)
	}
	write(`<Server port="8005"><Service><!-- <Connector port="8080" protocol="HTTP/1.1"/> --></Service></Server>`)
	if err := setTomcatPorts(path, 18080); err == nil {
		t.Fatal("a commented connector was edited")
	}
}
