package agent

import (
	"bufio"
	"net"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// 极简 mock redis：支持 PING/INFO/DBSIZE/SET/GET
func mockRedis(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	store := map[string]string{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					args, err := readCmd(r)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					switch strings.ToUpper(args[0]) {
					case "PING":
						c.Write([]byte("+PONG\r\n"))
					case "INFO":
						body := "redis_version:7.2.0\r\n"
						c.Write([]byte("$" + itoa(len(body)) + "\r\n" + body + "\r\n"))
					case "DBSIZE":
						c.Write([]byte(":" + itoa(len(store)) + "\r\n"))
					case "SET":
						store[args[1]] = args[2]
						c.Write([]byte("+OK\r\n"))
					case "GET":
						v, ok := store[args[1]]
						if !ok {
							c.Write([]byte("$-1\r\n"))
						} else {
							c.Write([]byte("$" + itoa(len(v)) + "\r\n" + v + "\r\n"))
						}
					default:
						c.Write([]byte("+OK\r\n"))
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), func() { ln.Close() }
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func readCmd(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if line[0] != '*' {
		return nil, nil
	}
	n := 0
	for _, ch := range strings.TrimRight(line[1:], "\r\n") {
		n = n*10 + int(ch-'0')
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		if _, err := r.ReadString('\n'); err != nil { // $len
			return nil, err
		}
		val, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		args = append(args, strings.TrimRight(val, "\r\n"))
	}
	return args, nil
}

func TestRedisPingAndQuery(t *testing.T) {
	addr, stop := mockRedis(t)
	defer stop()
	host, portStr, _ := net.SplitHostPort(addr)
	port := 0
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}
	c := proto.DBConn{Name: "r1", Type: "redis", Host: host, Port: port}

	p, err := redisPing(c)
	if err != nil || p["ok"] != true {
		t.Fatalf("ping: %v %v", p, err)
	}
	if p["version"] != "7.2.0" {
		t.Errorf("version=%v", p["version"])
	}
	if _, err := redisQuery(c, `SET foo bar`); err != nil {
		t.Fatal(err)
	}
	q, err := redisQuery(c, "GET foo")
	if err != nil || q["text"] != "bar" {
		t.Fatalf("get: %v %v", q, err)
	}
}

func TestSplitRedisArgs(t *testing.T) {
	got := splitRedisArgs(`SET k "a b c"`)
	if len(got) != 3 || got[2] != "a b c" {
		t.Errorf("%v", got)
	}
}

func TestRedisConnectIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer ln.Close()

	c, err := redisConnect(proto.DBConn{Host: "::1", Port: ln.Addr().(*net.TCPAddr).Port})
	if err != nil {
		t.Fatalf("connect to IPv6 Redis: %v", err)
	}
	defer c.close()
}
