package server

import (
	"bytes"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"jarpilot/internal/upgradebackup"
	"os"
	"runtime/debug"
	"time"
)

// upgradeFileWait bounds how long validation waits for another process,
// usually an antivirus scan, that holds the program just written.
const upgradeFileWait = time.Minute

const antivirusHint = "请在这台机器的杀毒或安全软件里查看拦截、隔离记录并放行它，或把控制端程序所在目录加入信任区，然后重试"

// waitReadable reads the whole file once, retrying while another process
// briefly holds it.
func waitReadable(path string, timeout time.Duration) error {
	return upgradebackup.RetryBusy(timeout, func() error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(io.Discard, f)
		return err
	})
}

// unreadableProgram explains a program that was received but cannot be read,
// without the internal path.
func unreadableProgram(err error) string {
	if os.IsNotExist(err) {
		return "上传的文件已完整收到，但写入的新程序随即不见了，多半被杀毒或安全软件隔离；" + antivirusHint
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Sprintf("上传的文件已完整收到，但读取新程序失败（%v），这通常是杀毒或安全软件拦截了它；%s", err, antivirusHint)
}

// serverProgramName is the release file name of jarpilot-server for a platform.
func serverProgramName(goos, goarch string) string {
	name := "jarpilot-server-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// serverProgramProblem explains why path cannot upgrade the target Server
// running on goos/goarch, naming what the file is and which file to pick, or
// returns "" when its build information matches. An empty goos or goarch
// skips the platform check. Only the build information is read; the file is
// not run.
func serverProgramProblem(path, goos, goarch, target string) string {
	info, err := buildinfo.ReadFile(path)
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return unreadableProgram(err) // the file could not be read, so nothing is known about it
	}
	if err != nil {
		return fmt.Sprintf("选择的文件%s，不是 jarpilot-server 程序；%s", describeUnknownFile(path), wantServerProgram(goos, goarch))
	}
	return serverBuildProblem(info, goos, goarch, target)
}

func serverBuildProblem(info *debug.BuildInfo, goos, goarch, target string) string {
	settings := map[string]string{}
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	platform := settings["GOOS"] + "/" + settings["GOARCH"]
	switch info.Path {
	case "jarpilot/cmd/jarpilot-server":
	case "jarpilot/cmd/jarpilot-agent":
		return fmt.Sprintf("选择的是 Agent 程序（jarpilot-agent，%s），不能用来升级控制端；%s", platform, wantServerProgram(goos, goarch))
	default:
		return fmt.Sprintf("选择的是其它 Go 程序（%s），不是 jarpilot-server；%s", info.Path, wantServerProgram(goos, goarch))
	}
	if goos != "" && goarch != "" && (settings["GOOS"] != goos || settings["GOARCH"] != goarch) {
		return fmt.Sprintf("选择的是 %s 平台的 jarpilot-server，%s是 %s/%s；%s", platform, target, goos, goarch, wantServerProgram(goos, goarch))
	}
	return ""
}

func wantServerProgram(goos, goarch string) string {
	if goos == "" || goarch == "" {
		return "请选择与控制端平台对应的 jarpilot-server 程序"
	}
	return "请选择 " + serverProgramName(goos, goarch)
}

// describeUnknownFile names a file that has no Go build information, and its
// size so a truncated download can be compared with the release file.
func describeUnknownFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "无法读取"
	}
	defer f.Close()
	head := make([]byte, 4)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	size := "大小未知"
	if fi, err := f.Stat(); err == nil {
		size = "大小 " + byteSize(fi.Size())
	}
	switch {
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return "是 zip 压缩包（" + size + "）"
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		return "是 gzip/tar.gz 压缩包（" + size + "）"
	case bytes.HasPrefix(head, []byte("MZ")), bytes.HasPrefix(head, []byte("\x7fELF")),
		bytes.Equal(head, []byte{0xcf, 0xfa, 0xed, 0xfe}), bytes.Equal(head, []byte{0xce, 0xfa, 0xed, 0xfe}):
		return "是可执行程序，但读不到 Go 构建信息（" + size + "，可能下载或复制不完整，或被压缩、改动过）"
	default:
		return "无法识别（" + size + "，可能下载不完整，或不是 JarPilot 的发布文件）"
	}
}

func byteSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d 字节", n)
	}
}
