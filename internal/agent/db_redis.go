package agent

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const redisDialTimeout = 5 * time.Second

type redisClient struct {
	conn net.Conn
	r    *bufio.Reader
}

func redisConnect(c proto.DBConn) (*redisClient, error) {
	// JoinHostPort keeps IPv6 literals (for example, ::1) valid by adding
	// brackets when needed.
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	conn, err := net.DialTimeout("tcp", addr, redisDialTimeout)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	rc := &redisClient{conn: conn, r: bufio.NewReader(conn)}
	if c.Password != "" {
		if _, err := rc.do("AUTH", c.Password); err != nil {
			conn.Close()
			return nil, fmt.Errorf("AUTH 失败: %w", err)
		}
	}
	if c.DBName != "" && c.DBName != "0" {
		if _, err := rc.do("SELECT", c.DBName); err != nil {
			conn.Close()
			return nil, fmt.Errorf("SELECT %s 失败: %w", c.DBName, err)
		}
	}
	return rc, nil
}

func (rc *redisClient) close() { rc.conn.Close() }

// do 发送命令并读取一个回复，格式化为字符串
func (rc *redisClient) do(args ...string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := rc.conn.Write([]byte(b.String())); err != nil {
		return "", err
	}
	return rc.readReply(0)
}

func (rc *redisClient) readReply(depth int) (string, error) {
	line, err := rc.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	if len(line) < 3 {
		return "", fmt.Errorf("协议错误")
	}
	typ := line[0]
	body := strings.TrimRight(line[1:], "\r\n")
	switch typ {
	case '+':
		return body, nil
	case '-':
		return "", fmt.Errorf("%s", body)
	case ':':
		return body, nil
	case '$':
		n, _ := strconv.Atoi(body)
		if n < 0 {
			return "(nil)", nil
		}
		buf := make([]byte, n+2)
		if _, err := readFull(rc.r, buf); err != nil {
			return "", err
		}
		return string(buf[:n]), nil
	case '*':
		n, _ := strconv.Atoi(body)
		if n < 0 {
			return "(nil)", nil
		}
		var parts []string
		for i := 0; i < n; i++ {
			p, err := rc.readReply(depth + 1)
			if err != nil {
				return "", err
			}
			parts = append(parts, fmt.Sprintf("%d) %s", i+1, p))
		}
		if len(parts) == 0 {
			return "(empty)", nil
		}
		return strings.Join(parts, "\n"), nil
	default:
		return "", fmt.Errorf("未知回复类型 %c", typ)
	}
}

func readFull(r *bufio.Reader, buf []byte) (int, error) {
	got := 0
	for got < len(buf) {
		n, err := r.Read(buf[got:])
		got += n
		if err != nil {
			return got, err
		}
	}
	return got, nil
}

func redisPing(c proto.DBConn) (map[string]any, error) {
	start := time.Now()
	rc, err := redisConnect(c)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	defer rc.close()
	if _, err := rc.do("PING"); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	ver := ""
	if info, err := rc.do("INFO", "server"); err == nil {
		for _, ln := range strings.Split(info, "\n") {
			if strings.HasPrefix(ln, "redis_version:") {
				ver = strings.TrimSpace(strings.TrimPrefix(ln, "redis_version:"))
				break
			}
		}
	}
	dbsize := ""
	if s, err := rc.do("DBSIZE"); err == nil {
		dbsize = s
	}
	return map[string]any{
		"ok": true, "latency_ms": time.Since(start).Milliseconds(),
		"version": ver, "info": "keys=" + dbsize,
	}, nil
}

func redisQuery(c proto.DBConn, cmd string) (map[string]any, error) {
	args := splitRedisArgs(cmd)
	if len(args) == 0 {
		return nil, fmt.Errorf("请输入 redis 命令，如 KEYS * 或 GET foo")
	}
	rc, err := redisConnect(c)
	if err != nil {
		return nil, err
	}
	defer rc.close()
	reply, err := rc.do(args...)
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": reply}, nil
}

// splitRedisArgs 支持双引号包裹带空格的参数
func splitRedisArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
		case r == ' ' && !inQ:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
