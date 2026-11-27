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

// infectedVerdict is in every message about a file that antivirus refused, so
// a parent recognises it in a child's reply.
const infectedVerdict = "判定为病毒或潜在不需要的软件"

// infectedFile explains a received file that antivirus judged a threat and
// will not let the Server open. what names the file, such as "上传的文件".
func infectedFile(what string) string {
	return what + "已完整收到，但控制端所在机器的杀毒软件（Windows 上通常是 Microsoft Defender）把它" + infectedVerdict +
		"并拦截了，可能已隔离，控制端读不了它。" + infectedAdvice("控制端所在机器", "控制端")
}

// infectedAdvice says how to let a trusted file through on machine, for the
// data and program directories of program.
func infectedAdvice(machine, program string) string {
	return "确认文件可信后再放行：JarPilot 的程序可以用发布附件里的 SHA256SUMS 核对，没有数字签名的程序容易被误报。然后在" + machine +
		"的“Windows 安全中心 → 病毒和威胁防护 → 保护历史记录”里找到这条记录，选择“允许在设备上”，并在“病毒和威胁防护设置 → 排除项”里加入" + program +
		"的数据目录和程序所在目录，再重试；用其他杀毒软件时，在它的隔离区和信任区里做同样的处理。"
}

// unreadableProgram explains a program that was received but cannot be read,
// without the internal path.
func unreadableProgram(err error) string {
	if upgradebackup.FileInfected(err) {
		return infectedFile("上传的新程序")
	}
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
