package agent

import (
	"net"
	"strconv"
	"time"

	"jarpilot/internal/proto"
)

const errCacheConsoleUnsupported = "InterSystems Caché 连接仅支持连通探测与临时端口代理，请开启端口代理后使用本地客户端连接"

func cachePing(c proto.DBConn) (map[string]any, error) {
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), sqlConnTimeout)
	if err != nil {
		return map[string]any{"ok": false, "error": redactSQLDataError(c, err).Error()}, nil
	}
	_ = conn.Close()
	return map[string]any{
		"ok":         true,
		"latency_ms": time.Since(start).Milliseconds(),
		"version":    "TCP 连通",
	}, nil
}
