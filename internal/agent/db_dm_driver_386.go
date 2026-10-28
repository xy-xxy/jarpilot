//go:build 386

package agent

import (
	"net"
	"net/url"
	"strconv"

	_ "github.com/ganl/go-dm"

	"jarpilot/internal/proto"
)

// This older public mirror is the variant that builds with Go 1.20 on 386.
func dmDSN(c proto.DBConn) string {
	u := &url.URL{Scheme: "dm", Host: net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), User: url.UserPassword(c.User, c.Password)}
	params := url.Values{"connectTimeout": {"8000"}, "socketTimeout": {"15"}}
	if c.DBName != "" {
		params.Set("schema", c.DBName)
	}
	u.RawQuery = params.Encode()
	return u.String()
}
