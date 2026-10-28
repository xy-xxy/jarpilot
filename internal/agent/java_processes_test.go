package agent

import (
	"reflect"
	"runtime"
	"testing"
)

func TestFilterJavaProcesses(t *testing.T) {
	java, javaw := "/usr/bin/java", "/usr/bin/javaw"
	if runtime.GOOS == "windows" {
		java, javaw = `C:\jdk\bin\java.exe`, `C:\jdk\bin\javaw.exe`
	}
	got := filterJavaProcesses([]JavaProcess{{PID: 12, Name: "/tmp/not-java"}, {PID: 8, Name: java, Jar: "app.jar"}, {PID: 4, Name: javaw}, {PID: 8, Name: java}, {PID: -1, Name: java}})
	want := []JavaProcess{{PID: 4, Name: javaProcessName(javaw)}, {PID: 8, Name: javaProcessName(java), Jar: "app.jar"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestFilterManagedProcesses(t *testing.T) {
	java, redis, minio, rustfs := "/usr/bin/java", "/usr/bin/redis-server", "/opt/minio", "/opt/rustfs"
	if runtime.GOOS == "windows" {
		java, redis, minio, rustfs = `C:\jdk\java.exe`, `C:\redis\redis-server.exe`, `C:\minio\minio.exe`, `C:\rustfs\rustfs.exe`
	}
	got := filterManagedProcesses([]JavaProcess{
		{PID: 5, Name: minio}, {PID: 3, Name: java, Jar: "/opt/nacos/target/nacos-server.jar"},
		{PID: 2, Name: redis}, {PID: 6, Name: rustfs}, {PID: 4, Name: "/tmp/python"}, {PID: 2, Name: redis},
	})
	if len(got) != 4 || got[0].Kind != "redis" || got[1].Kind != "nacos" || got[2].Kind != "minio" || got[3].Kind != "rustfs" {
		t.Fatalf("managed process picker result: %+v", got)
	}
}

func TestVersionedNacosJarIsDiscoverable(t *testing.T) {
	java := "/usr/bin/java"
	if runtime.GOOS == "windows" {
		java = `C:\jdk\bin\java.exe`
	}
	for _, jar := range []string{"/opt/nacos/target/nacos-server.jar", "/opt/nacos/target/nacos-server-3.0.0.jar"} {
		if got := managedProcessKind(java, jar); got != "nacos" {
			t.Fatalf("%s classified as %q", jar, got)
		}
	}
}
