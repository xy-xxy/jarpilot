package proto

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const FileChunkSize = 256 << 10
const MaxFileSize int64 = 2 << 30

type FileChunkRequest struct {
	TransferID string `json:"transfer_id"`
	FileID     string `json:"file_id"`
	Offset     int64  `json:"offset"`
}

type FileChunk struct {
	TransferID string `json:"transfer_id"`
	FileID     string `json:"file_id"`
	Offset     int64  `json:"offset"`
	Data       []byte `json:"data"`
	EOF        bool   `json:"eof"`
}

// NormalizeDownloadBase rejects credentials and URL suffixes that would change
// the file endpoint or expose a control token to an unintended URL.
func NormalizeDownloadBase(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", fmt.Errorf("下载基址必须为不含账号、查询参数或片段的 http(s)://主机[:端口][/前缀]")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("下载基址端口无效")
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}
