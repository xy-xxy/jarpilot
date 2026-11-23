// Package logfile reads, decodes and truncates service log files. It is shared
// by the Agent and the Server, which reads its own logs the same way.
package logfile

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"jarpilot/internal/pathsafe"
)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// Decode 日志编码处理（逐行，应对同一文件里 UTF-8 与 GBK 混排）：
//
//	""/utf-8  原样返回
//	auto      合法 UTF-8 的行保留，其余按 GB18030 转码（默认，混合文件两边都不乱）
//	gbk       非 ASCII 行一律按 GB18030 转码（应对极少数 GBK 字节恰好是合法 UTF-8 的情况）
func Decode(lines []string, mode string) {
	m := strings.ToLower(mode)
	if m == "" || m == "utf-8" || m == "utf8" {
		return
	}
	force := m == "gbk"
	dec := simplifiedchinese.GB18030.NewDecoder()
	for i, l := range lines {
		if isASCII(l) {
			continue
		}
		if !force && utf8.ValidString(l) {
			continue
		}
		if b, _, err := transform.Bytes(dec, []byte(l)); err == nil {
			lines[i] = string(b)
		}
	}
}

// ReadLastLines 从文件尾部读取最后 n 行
func ReadLastLines(path string, n int) ([]string, error) {
	if n <= 0 {
		n = 100
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := fi.Size()
	const chunk = 64 * 1024
	var buf []byte
	offset := size
	for offset > 0 && bytes.Count(buf, []byte{'\n'}) <= n {
		readSize := int64(chunk)
		if offset < readSize {
			readSize = offset
		}
		offset -= readSize
		part := make([]byte, readSize)
		if _, err := f.ReadAt(part, offset); err != nil && err != io.EOF {
			return nil, err
		}
		buf = append(part, buf...)
	}
	lines := bytes.Split(bytes.TrimRight(buf, "\n"), []byte{'\n'})
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = string(l)
	}
	return out, nil
}

// Resolve confines a log to its configured root and refuses leaf symlinks
// and special files. A missing log is a valid, empty log; it is never created here.
func Resolve(base, name string) (string, error) {
	target, err := pathsafe.Contained(base, name)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return target, nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("只能操作普通日志文件，不能使用目录或符号链接")
	}
	return target, nil
}

// TruncateLogFile preserves the inode and any append descriptors held by running
// services. Open without O_TRUNC so identity can be checked before clearing it.
func Truncate(base, name string) error {
	target, err := Resolve(base, name)
	if err != nil {
		return err
	}
	before, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_WRONLY, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return fmt.Errorf("日志文件在操作期间发生变化，拒绝清空")
	}
	if _, err := Resolve(base, name); err != nil {
		return err
	}
	current, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(current, opened) {
		return fmt.Errorf("日志文件在操作期间发生变化，拒绝清空")
	}
	links, err := logFileLinkCount(f)
	if err != nil {
		return fmt.Errorf("无法确认日志文件硬链接数量，拒绝清空: %w", err)
	}
	if links != 1 {
		return fmt.Errorf("日志文件存在多个硬链接或链接数量异常，拒绝清空以保护其它文件")
	}
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("清空日志失败: %w", err)
	}
	return f.Close()
}
