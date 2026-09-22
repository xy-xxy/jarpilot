package agent

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// ProcessDetails describes one verified live process. Args includes argv[0].
// WorkingDir is empty when the OS cannot supply it; callers must never guess it.
type ProcessDetails struct {
	PID        int
	Identity   string
	Executable string
	Args       []string
	WorkingDir string
}

func inspectJavaProcess(pid int) (ProcessDetails, error) {
	identity, err := processIdentity(pid)
	if err != nil {
		return ProcessDetails{}, err
	}
	details, err := inspectProcess(pid)
	if err != nil {
		return ProcessDetails{}, err
	}
	if !filepath.IsAbs(details.Executable) {
		return ProcessDetails{}, fmt.Errorf("无法读取进程的真实可执行文件路径")
	}
	name := filepath.Base(details.Executable)
	valid := name == "java" || name == "javaw"
	if runtime.GOOS == "windows" {
		valid = strings.EqualFold(name, "java.exe") || strings.EqualFold(name, "javaw.exe")
	}
	if !valid {
		return ProcessDetails{}, fmt.Errorf("PID %d 的可执行程序不是 java/javaw", pid)
	}
	jar, err := javaJarArgument(details.Args)
	if err != nil {
		return ProcessDetails{}, err
	}
	if !filepath.IsAbs(jar) && !filepath.IsAbs(details.WorkingDir) {
		return ProcessDetails{}, fmt.Errorf("无法读取进程工作目录，不能确认相对 JAR 路径 %q", jar)
	}
	after, err := processIdentity(pid)
	if err != nil {
		return ProcessDetails{}, err
	}
	if after != identity {
		return ProcessDetails{}, fmt.Errorf("检查期间 PID %d 已被其它进程复用", pid)
	}
	details.PID, details.Identity = pid, identity
	return details, nil
}

// javaJarArgument recognizes the launch target rather than an application's own '-jar' argument.
func javaJarArgument(args []string) (string, error) {
	index, err := javaJarIndex(args)
	if err != nil {
		return "", err
	}
	return args[index+1], nil
}

// javaJarIndex returns the launcher -jar index so JVM and application arguments remain distinct.
func javaJarIndex(args []string) (int, error) {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "-jar" {
			if i+1 >= len(args) || args[i+1] == "" {
				return -1, fmt.Errorf("Java -jar 缺少目标文件")
			}
			return i, nil
		}
		if arg == "" || !strings.HasPrefix(arg, "-") || arg == "--" || arg == "-m" || arg == "--module" || strings.HasPrefix(arg, "--module=") || arg == "--source" || strings.HasPrefix(arg, "--source=") {
			break
		}
		switch arg {
		case "-cp", "-classpath", "--class-path", "-p", "--module-path", "--upgrade-module-path", "--add-modules", "--limit-modules", "--add-exports", "--add-opens", "--add-reads", "--patch-module", "--enable-native-access":
			i++ // Its value may itself equal '-jar'; it is not the launch mode.
			if i >= len(args) {
				return -1, fmt.Errorf("Java 参数 %q 缺少值", arg)
			}
		}
	}
	return -1, fmt.Errorf("该 Java 进程不是通过明确的 -jar 参数启动，无法接管")
}
