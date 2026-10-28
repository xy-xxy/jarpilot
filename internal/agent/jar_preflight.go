package agent

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxJarClassEntries = 100000

// JarPreflight reports the highest base class version visible in the outer
// archive. Multi-release variant classes are omitted because Java selects
// only variants compatible with its own runtime version.
type JarPreflight struct {
	Checked      bool   `json:"checked"`
	Compatible   bool   `json:"compatible"`
	RequiredJava int    `json:"required_java,omitempty"`
	SelectedJava int    `json:"selected_java,omitempty"`
	Class        string `json:"class,omitempty"`
	JavaPath     string `json:"java_path,omitempty"`
	Warning      string `json:"warning,omitempty"`
}

func inspectJarClasses(path string) (int, string, string, error) {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return 0, "", "", fmt.Errorf("文件不是可解析的 JAR/ZIP: %w", err)
	}
	defer reader.Close()
	if len(reader.File) > maxJarClassEntries {
		return 0, "", "", fmt.Errorf("JAR 文件条目过多，无法安全预检")
	}
	maxMajor, className := 0, ""
	for _, file := range reader.File {
		name := file.Name
		if !strings.HasSuffix(strings.ToLower(name), ".class") || strings.HasPrefix(strings.ToUpper(name), "META-INF/VERSIONS/") {
			continue
		}
		body, err := file.Open()
		if err != nil {
			return 0, "", "", fmt.Errorf("读取 class %s 失败: %w", name, err)
		}
		var header [8]byte
		_, readErr := io.ReadFull(body, header[:])
		closeErr := body.Close()
		if readErr != nil || closeErr != nil || binary.BigEndian.Uint32(header[:4]) != 0xCAFEBABE {
			return 0, "", "", fmt.Errorf("JAR 包含无效 class: %s", name)
		}
		major := int(binary.BigEndian.Uint16(header[6:]))
		if major > maxMajor {
			maxMajor, className = major, name
		}
	}
	if maxMajor == 0 {
		return 0, "", "外层 JAR 未找到 class 文件，无法判断所需 Java 版本", nil
	}
	if maxMajor < 45 {
		return 0, "", "", fmt.Errorf("JAR 包含无效 class 版本 %d", maxMajor)
	}
	return maxMajor - 44, className, "", nil
}

var javaVersionLine = regexp.MustCompile(`(?m)(?:openjdk|java)(?: version)?\s+"?(1\.\d+|\d+)(?:[.\s"+-]|$)`)

func parseJavaMajor(output string) (int, error) {
	match := javaVersionLine.FindStringSubmatch(strings.ToLower(output))
	if len(match) < 2 {
		return 0, fmt.Errorf("无法识别 java -version 输出")
	}
	version := match[1]
	if strings.HasPrefix(version, "1.") {
		version = strings.TrimPrefix(version, "1.")
	}
	major, err := strconv.Atoi(version)
	if err != nil || major < 1 {
		return 0, fmt.Errorf("无效 Java 版本 %q", match[1])
	}
	return major, nil
}

func probeJavaMajor(javaPath string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, javaPath, "-version").CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("读取 JDK 版本失败 (%s): %w", javaPath, err)
	}
	major, err := parseJavaMajor(string(output))
	if err != nil {
		return 0, fmt.Errorf("读取 JDK 版本失败 (%s): %w", javaPath, err)
	}
	return major, nil
}

func CheckJarCompatibility(spec *ServiceSpec, cfg *AgentConfig, jarPath string) (JarPreflight, error) {
	if spec == nil || cfg == nil {
		return JarPreflight{}, fmt.Errorf("缺少服务或 Agent 配置")
	}
	if len(spec.Exec) > 0 {
		return JarPreflight{Compatible: true, Warning: "服务使用自定义 exec，无法确认实际 Java 命令，已跳过版本预检"}, nil
	}
	required, className, warning, err := inspectJarClasses(jarPath)
	if err != nil {
		return JarPreflight{}, err
	}
	if required == 0 {
		return JarPreflight{Compatible: true, Warning: warning}, nil
	}
	javaPath := ResolveJava(spec, cfg)
	selected, err := probeJavaMajor(javaPath)
	if err != nil {
		return JarPreflight{}, err
	}
	return JarPreflight{Checked: true, Compatible: selected >= required, RequiredJava: required,
		SelectedJava: selected, Class: className, JavaPath: javaPath}, nil
}

func (p JarPreflight) CompatibilityError() error {
	if !p.Checked || p.Compatible {
		return nil
	}
	return fmt.Errorf("JAR 中的 %s 需要 Java %d 或更新版本（class file %d），当前所选 JDK 为 Java %d；请先更换该服务的 JDK", p.Class, p.RequiredJava, p.RequiredJava+44, p.SelectedJava)
}
