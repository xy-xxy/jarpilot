package proto

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const FileChunkSize = 256 << 10
const MaxFileSize int64 = 2 << 30
const AgentUpgradeChunkSize int64 = 32 << 10

// AgentUpgradeTimeout allows roughly 8 KiB/s plus setup time. Large uploads
// may take hours on a weak link; per-chunk idle deadlines detect stalls sooner.
func AgentUpgradeTimeout(size int64) time.Duration {
	const minimum = 10 * time.Minute
	const maximum = 12 * time.Hour
	if size <= 0 {
		return minimum
	}
	seconds := size / (8 << 10)
	if size%(8<<10) != 0 {
		seconds++
	}
	limit := minimum + time.Duration(seconds)*time.Second
	if limit > maximum {
		return maximum
	}
	return limit
}

// FileTransferTimeout is shared by all uploads. Small files get enough time
// for repeated short network interruptions, while large files scale by size.
func FileTransferTimeout(size int64) time.Duration {
	const minimum = 30 * time.Minute
	if timeout := AgentUpgradeTimeout(size); timeout > minimum {
		return timeout
	}
	return minimum
}

type FileChunkRequest struct {
	TransferID       string `json:"transfer_id"`
	FileID           string `json:"file_id"`
	Offset           int64  `json:"offset"`
	Concurrency      int    `json:"concurrency,omitempty"`
	ConcurrencyEpoch uint64 `json:"concurrency_epoch,omitempty"`
}

type FileChunk struct {
	TransferID string `json:"transfer_id"`
	FileID     string `json:"file_id"`
	Offset     int64  `json:"offset"`
	Data       []byte `json:"data"`
	EOF        bool   `json:"eof"`
	// Paused: the distribution is held, and no data comes with this reply; ask
	// for the same offset again after RetryAfterMS. Only Agents that report
	// NodeInfo.TransferPause are sent such a reply.
	Paused       bool `json:"paused,omitempty"`
	RetryAfterMS int  `json:"retry_after_ms,omitempty"`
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
