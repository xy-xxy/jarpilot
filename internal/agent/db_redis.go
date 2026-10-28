package agent

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const redisDialTimeout = 5 * time.Second

const (
	// Worst-case JSON escaping expands one byte to six characters. Keep raw
	// command replies below the 32 MiB Agent control-message frame even then.
	redisReplyMaxBytes = 4 << 20
	redisReplyMaxItems = 16384
	redisReplyMaxDepth = 32
	redisReplyMaxLine  = 64 << 10
)

type redisReply struct {
	kind  byte
	text  string
	array []redisReply
	isNil bool
}

type redisReplyBudget struct{ bytes, items int }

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
	if c.Password != "" || c.User != "" {
		args := []string{"AUTH", c.Password}
		if c.User != "" {
			args = []string{"AUTH", c.User, c.Password}
		}
		if _, err := rc.do(args...); err != nil {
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
	reply, err := rc.doValue(args...)
	if err != nil {
		return "", err
	}
	return formatRedisReply(reply)
}

func (rc *redisClient) doValue(args ...string) (redisReply, error) {
	_ = rc.conn.SetDeadline(time.Now().Add(10 * time.Second))
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	data := []byte(b.String())
	for len(data) > 0 {
		n, err := rc.conn.Write(data)
		if err != nil {
			return redisReply{}, err
		}
		if n == 0 {
			return redisReply{}, io.ErrShortWrite
		}
		data = data[n:]
	}
	reply, err := rc.readRESP(0, &redisReplyBudget{bytes: redisReplyMaxBytes, items: redisReplyMaxItems})
	if err == nil && reply.kind == '-' {
		err = fmt.Errorf("%s", reply.text)
	}
	return reply, err
}

func (rc *redisClient) readReply(depth int) (string, error) {
	reply, err := rc.readRESP(depth, &redisReplyBudget{bytes: redisReplyMaxBytes, items: redisReplyMaxItems})
	if err != nil {
		return "", err
	}
	return formatRedisReply(reply)
}

func formatRedisReply(reply redisReply) (string, error) {
	if reply.isNil {
		return "(nil)", nil
	}
	if reply.kind == '-' {
		return "", fmt.Errorf("%s", reply.text)
	}
	if reply.kind != '*' {
		return reply.text, nil
	}
	if len(reply.array) == 0 {
		return "(empty)", nil
	}
	parts := make([]string, 0, len(reply.array))
	for i, item := range reply.array {
		value, err := formatRedisReply(item)
		if err != nil {
			return "", err
		}
		parts = append(parts, fmt.Sprintf("%d) %s", i+1, value))
	}
	return strings.Join(parts, "\n"), nil
}

func (rc *redisClient) readRESP(depth int, budget *redisReplyBudget) (redisReply, error) {
	if depth < 0 || depth > redisReplyMaxDepth || budget.items <= 0 {
		return redisReply{}, fmt.Errorf("Redis 回复嵌套层数或元素数超出限制")
	}
	budget.items--
	var line []byte
	for {
		part, err := rc.r.ReadSlice('\n')
		budget.bytes -= len(part)
		if budget.bytes < 0 || len(line)+len(part) > redisReplyMaxLine {
			return redisReply{}, fmt.Errorf("Redis 回复超出大小限制")
		}
		line = append(line, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return redisReply{}, err
		}
		break
	}
	if len(line) < 3 || line[len(line)-2] != '\r' {
		return redisReply{}, fmt.Errorf("Redis 协议错误：缺少 CRLF")
	}
	reply := redisReply{kind: line[0], text: string(line[1 : len(line)-2])}
	switch reply.kind {
	case '+', '-':
		return reply, nil
	case ':':
		if _, err := strconv.ParseInt(reply.text, 10, 64); err != nil {
			return redisReply{}, fmt.Errorf("Redis 整数回复无效")
		}
		return reply, nil
	case '$', '*':
		n, err := strconv.ParseInt(reply.text, 10, 64)
		if err != nil || n < -1 {
			return redisReply{}, fmt.Errorf("Redis 回复长度无效")
		}
		if n == -1 {
			reply.isNil = true
			return reply, nil
		}
		if reply.kind == '$' {
			if n > int64(budget.bytes)-2 {
				return redisReply{}, fmt.Errorf("Redis 回复超出大小限制")
			}
			buf := make([]byte, int(n)+2)
			if _, err := io.ReadFull(rc.r, buf); err != nil {
				return redisReply{}, err
			}
			budget.bytes -= len(buf)
			if buf[len(buf)-2] != '\r' || buf[len(buf)-1] != '\n' {
				return redisReply{}, fmt.Errorf("Redis bulk 回复缺少 CRLF")
			}
			reply.text = string(buf[:len(buf)-2])
			return reply, nil
		}
		if n > int64(budget.items) {
			return redisReply{}, fmt.Errorf("Redis 数组回复超出元素数限制")
		}
		capacity := int(n)
		if capacity > 256 {
			capacity = 256
		}
		reply.array = make([]redisReply, 0, capacity)
		for i := int64(0); i < n; i++ {
			child, err := rc.readRESP(depth+1, budget)
			if err != nil {
				return redisReply{}, err
			}
			reply.array = append(reply.array, child)
		}
		return reply, nil
	default:
		return redisReply{}, fmt.Errorf("未知 Redis 回复类型 %c", reply.kind)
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
		return nil, fmt.Errorf("请输入 redis 命令，如 SCAN 0 或 GET foo")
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
