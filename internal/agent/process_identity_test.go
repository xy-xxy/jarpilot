package agent

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestProcessIdentityHelper(t *testing.T) {
	if os.Getenv("JARPILOT_IDENTITY_TEST") != "1" {
		return
	}
	fmt.Println("ready")
	time.Sleep(350 * time.Millisecond)
	os.Exit(0)
}

func TestProcessIdentityStableAndExited(t *testing.T) {
	first, err := processIdentity(os.Getpid())
	if err != nil || first == "" {
		t.Fatalf("current identity: %q %v", first, err)
	}
	second, err := processIdentity(os.Getpid())
	if err != nil || second != first {
		t.Fatalf("unstable identity: %q %v", second, err)
	}
	for _, pid := range []int{0, -1, 2147483647} {
		if _, err := processIdentity(pid); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing pid %d: %v", pid, err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessIdentityHelper$", "--", "-jar", "fake.jar")
	cmd.Env = append(os.Environ(), "JARPILOT_IDENTITY_TEST=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	child, err := processIdentity(cmd.Process.Pid)
	if err != nil || child == "" || child == first {
		t.Fatalf("child identity: %q %v", child, err)
	}
	if _, err := inspectJavaProcess(cmd.Process.Pid); err == nil {
		t.Fatal("non-Java binary with spoofed -jar accepted")
	}
	// Do not reap yet: a zombie must count as exited so handoff does not wait forever.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, err = processIdentity(cmd.Process.Pid)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil {
			t.Fatalf("unexpected live/zombie query error: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("exited but unreaped process was still reported alive")
}

func TestInspectProcessPreservesArguments(t *testing.T) {
	details, err := inspectProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(details.Executable) {
		t.Fatalf("executable=%q", details.Executable)
	}
	if !reflect.DeepEqual(details.Args, os.Args) {
		t.Fatalf("args mismatch: got %q want %q", details.Args, os.Args)
	}
	if runtime.GOOS != "windows" {
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		cwd, err = filepath.EvalSymlinks(cwd)
		if err != nil {
			t.Fatal(err)
		}
		if details.WorkingDir != cwd {
			t.Fatalf("cwd=%q want %q", details.WorkingDir, cwd)
		}
	}
}

func TestJavaJarArgument(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"java", "-Xmx256m", "-Dlabel=two words", "-jar", "/tmp/two words.jar", "-jar", "ignored.jar"}, "/tmp/two words.jar"},
		{[]string{"java", "-cp", "-jar", "Main"}, ""},
		{[]string{"java", "Main", "-jar", "wrong.jar"}, ""},
		{[]string{"java", "--module", "example/Main", "-jar", "wrong.jar"}, ""},
		{[]string{"java", "--source=21", "Main.java", "-jar", "wrong.jar"}, ""},
		{[]string{"java", "--add-opens", "a/b=ALL-UNNAMED", "-jar", "app.jar"}, "app.jar"},
		{[]string{"java", "-jar"}, ""},
		{[]string{"java", "-jar", ""}, ""},
		{[]string{"java", "-cp"}, ""},
		{[]string{"java", "@options.txt"}, ""},
	} {
		got, err := javaJarArgument(tt.args)
		if got != tt.want || ((err != nil) != (tt.want == "")) {
			t.Errorf("args=%q: got %q,%v want %q", tt.args, got, err, tt.want)
		}
	}
}

func TestInspectRunningJavaJar(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("Java toolchain not installed")
	}
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not installed")
	}
	jarTool, err := exec.LookPath("jar")
	if err != nil {
		t.Skip("jar tool not installed")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "IdentityTest.java")
	if err := os.WriteFile(source, []byte("public class IdentityTest { public static void main(String[] a) throws Exception { System.out.println(\"ready\"); Thread.sleep(60000); } }"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(javac, "-d", dir, source).CombinedOutput(); err != nil {
		t.Skipf("Java compiler unavailable: %v %s", err, out)
	}
	jar := filepath.Join(dir, "service with spaces.jar")
	if out, err := exec.Command(jarTool, "cfe", jar, "IdentityTest", "-C", dir, "IdentityTest.class").CombinedOutput(); err != nil {
		t.Fatalf("jar: %v %s", err, out)
	}
	cmd := exec.Command(java, "-Didentity.test=two words", "-jar", jar, "argument with spaces", "", "quote\"test")
	cmd.Dir = dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("java startup: %q %v", line, err)
	}
	details, err := inspectJavaProcess(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(details.Args[1:], cmd.Args[1:]) {
		t.Fatalf("Java args=%q want %q", details.Args, cmd.Args)
	}
	if details.Identity == "" || details.PID != cmd.Process.Pid {
		t.Fatalf("missing identity: %+v", details)
	}
	actualJar, err := javaJarArgument(details.Args)
	if err != nil || actualJar != jar {
		t.Fatalf("jar=%q err=%v", actualJar, err)
	}
}
