package agent

import (
	"bytes"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// DecodeLogLines 日志编码处理（逐行，应对同一文件里 UTF-8 与 GBK 混排）：
//
//	""/utf-8  原样返回
//	auto      合法 UTF-8 的行保留，其余按 GB18030 转码（默认，混合文件两边都不乱）
//	gbk       非 ASCII 行一律按 GB18030 转码（应对极少数 GBK 字节恰好是合法 UTF-8 的情况）
func DecodeLogLines(lines []string, mode string) {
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
