package agent

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Overridable in tests.
var (
	installOS   = runtime.GOOS
	installArch = runtime.GOARCH
)

// CDM (达梦新云缓存数据库) packages install below this prefix; their sample
// configuration refers to it by absolute path.
const (
	cdmProgram       = "cdm_server"
	cdmLicense       = "cdm_server.key"
	cdmPackagePrefix = "/opt/dmncdb/cdm"
)

// packageFormat recognises the archives accepted in place of a bare program.
func packageFormat(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 4)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	head = head[:n]
	switch {
	case bytes.Equal(head, rpmLeadMagic):
		return "rpm", nil
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return "zip", nil
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		return "tgz", nil
	}
	return "", nil
}

func extractPackage(format, src, dest string) error {
	switch format {
	case "rpm":
		return extractRPM(src, dest)
	case "zip":
		_, err := extractZip(src, dest, false)
		return err
	case "tgz":
		return extractTarGz(src, dest)
	}
	return fmt.Errorf("不支持的安装包格式 %q", format)
}

// checkProgram rejects files that cannot run on this machine, so that a wrong
// upload is explained immediately instead of failing at every start.
func checkProgram(path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 20)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return fmt.Errorf("读取程序文件失败: %w", err)
	}
	head = head[:n]
	system := ""
	switch {
	case bytes.HasPrefix(head, []byte("\x7fELF")):
		system = "linux"
	case bytes.HasPrefix(head, []byte("MZ")):
		system = "windows"
	case bytes.HasPrefix(head, []byte{0xcf, 0xfa, 0xed, 0xfe}), bytes.HasPrefix(head, []byte{0xce, 0xfa, 0xed, 0xfe}), bytes.HasPrefix(head, []byte{0xca, 0xfe, 0xba, 0xbe}):
		system = "darwin"
	case bytes.HasPrefix(head, []byte("#!")) && installOS != "windows":
		return nil
	default:
		return fmt.Errorf("%s 不是可执行程序，请上传编译好的程序文件或安装包（.rpm/.zip/.tar.gz）", name)
	}
	if system != installOS {
		return fmt.Errorf("%s 是 %s 程序，目标机器是 %s", name, osLabel(system), osLabel(installOS))
	}
	if system != "linux" || len(head) < 20 {
		return nil
	}
	order := binary.ByteOrder(binary.LittleEndian)
	if head[5] == 2 {
		order = binary.BigEndian
	}
	machine := order.Uint16(head[18:20])
	// 32-bit builds of the same family may run, so only other families fail.
	runnable := map[string][]uint16{"amd64": {62, 3}, "arm64": {183, 40}, "386": {3}}[installArch]
	for _, m := range runnable {
		if m == machine {
			return nil
		}
	}
	if len(runnable) == 0 {
		return nil
	}
	label := map[uint16]string{3: "x86", 40: "ARM", 62: "x86_64", 183: "ARM64", 8: "MIPS", 21: "PPC64", 258: "LoongArch"}[machine]
	if label == "" {
		label = fmt.Sprintf("未知(%d)", machine)
	}
	return fmt.Errorf("%s 是 %s 程序，目标机器 CPU 是 %s，请换对应 CPU 的版本", name, label, installArch)
}

func osLabel(name string) string {
	if label := map[string]string{"linux": "Linux", "windows": "Windows", "darwin": "macOS"}[name]; label != "" {
		return label
	}
	return name
}

// findProgram returns the shallowest regular file named name below root.
func findProgram(root, name string) (string, error) {
	found, depth := "", 0
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || d.Name() != name && !(installOS == "windows" && strings.EqualFold(d.Name(), name)) {
			return nil
		}
		if level := strings.Count(path, string(filepath.Separator)); found == "" || level < depth {
			found, depth = path, level
		}
		return nil
	})
	return found, err
}

// stageProgram places the uploaded program, or the one contained in the
// uploaded package, at dst. DLLs next to a packaged program move with it.
func stageProgram(kind, upload, scratch, dst string) error {
	format, err := packageFormat(upload)
	if err != nil {
		return err
	}
	program, label := upload, "上传的文件"
	if format != "" {
		root := filepath.Join(scratch, "package")
		if err := extractPackage(format, upload, root); err != nil {
			return fmt.Errorf("解压安装包失败: %w", err)
		}
		name := kind
		if kind == "redis" {
			name = "redis-server"
		}
		if installOS == "windows" {
			name += ".exe"
		}
		if program, err = findProgram(root, name); err != nil {
			return err
		}
		if program == "" {
			if source, err := findProgram(root, "server.c"); kind == "redis" && err == nil && source != "" {
				return fmt.Errorf("这是 Redis 源码包，不能直接运行；请先编译后上传 src/redis-server，或改传 Redis 的 .rpm / .zip 安装包")
			}
			return fmt.Errorf("安装包中没有 %s，请确认上传的是适用于 %s 的安装包", name, osLabel(installOS))
		}
		label = "安装包里的 " + name
	}
	if err := checkProgram(program, label); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if format != "" && installOS == "windows" {
		libraries, err := filepath.Glob(filepath.Join(filepath.Dir(program), "*.[dD][lL][lL]"))
		if err != nil {
			return err
		}
		for _, library := range libraries {
			if err := os.Rename(library, filepath.Join(filepath.Dir(dst), filepath.Base(library))); err != nil {
				return err
			}
		}
	}
	if err := os.Rename(program, dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0o755)
}

// stageCDM unpacks a CDM package and moves its installation directory (the one
// holding bin/cdm_server) to dst.
func stageCDM(upload, scratch, dst string, license []byte) error {
	format, err := packageFormat(upload)
	if err != nil {
		return err
	}
	if format == "" {
		return fmt.Errorf("请上传达梦官方 CDM 安装包（.rpm），或由安装目录打成的 .tar.gz / .zip")
	}
	root := filepath.Join(scratch, "package")
	if err := extractPackage(format, upload, root); err != nil {
		return fmt.Errorf("解压 CDM 安装包失败: %w", err)
	}
	program, err := findProgram(root, cdmProgram)
	if err != nil {
		return err
	}
	if program == "" || filepath.Base(filepath.Dir(program)) != "bin" {
		return fmt.Errorf("安装包中没有 bin/%s，请确认上传的是达梦新云缓存数据库（CDM）安装包", cdmProgram)
	}
	if err := checkProgram(program, "安装包里的 "+cdmProgram); err != nil {
		return err
	}
	if err := os.Chmod(program, 0o755); err != nil {
		return err
	}
	if len(license) > 0 {
		key := filepath.Join(filepath.Dir(program), cdmLicense)
		if err := os.Rename(key, key+".bak"); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.WriteFile(key, license, 0o644); err != nil {
			return fmt.Errorf("写入授权文件失败: %w", err)
		}
	}
	home := filepath.Dir(filepath.Dir(program))
	if home == root {
		// The archive holds bin/ at its top level; its root is the home.
		return os.Rename(root, dst)
	}
	return os.Rename(home, dst)
}

// cdmConfig derives an instance configuration from the packaged sample. Only
// the directives JarPilot owns are replaced; everything else keeps the vendor
// default. CDM reads Redis-style "name value" lines.
func cdmConfig(sample []byte, home, bind string, port int, dataDir, password string) []byte {
	settings := []struct{ name, value string }{
		{"bind", bind}, {"port", fmt.Sprint(port)}, {"daemonize", "no"}, {"dir", dataDir}, {"requirepass", password},
	}
	owned := map[string]bool{}
	for _, s := range settings {
		owned[s.name] = true
	}
	var out bytes.Buffer
	sample = bytes.ReplaceAll(sample, []byte(cdmPackagePrefix), []byte(home))
	for _, line := range bytes.Split(bytes.TrimRight(sample, "\r\n"), []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		if fields := bytes.Fields(line); len(fields) > 0 && owned[strings.ToLower(string(fields[0]))] {
			continue
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	out.WriteString("\n# JarPilot\n")
	for _, s := range settings {
		fmt.Fprintf(&out, "%s %s\n", s.name, s.value)
	}
	return out.Bytes()
}

// cdmSample returns the sample configuration shipped in the package, if any.
func cdmSample(home string) ([]byte, error) {
	for _, rel := range []string{"conf/config_templates/cdm_server.ini", "conf/cdm_server.ini"} {
		path, err := containedPath(home, rel)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > maxEditSize {
			return nil, fmt.Errorf("CDM 配置样例 %s 无效", rel)
		}
		return os.ReadFile(path)
	}
	return nil, nil
}
