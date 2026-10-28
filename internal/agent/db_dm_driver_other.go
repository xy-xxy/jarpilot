//go:build !386

package agent

import (
	"net"
	"strconv"

	_ "gitee.com/chunanyong/dm"

	"jarpilot/internal/proto"
)

// This mirror parses the userinfo and query string itself without URL decoding.
func dmDSN(c proto.DBConn) string {
	dsn := "dm://" + c.User + ":" + c.Password + "@" + net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) + "?connectTimeout=8000&socketTimeout=15"
	if c.DBName != "" {
		dsn += "&schema=" + c.DBName
	}
	return dsn
}
