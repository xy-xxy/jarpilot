package agent

import (
	"bufio"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"log"
	"net"
	"os"
	"runtime"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

// 正向连接（控制端拨号连 agent）：裸 TCP + 换行分隔 JSON。
// 握手：控制端连上后先发一行 token；agent 校验通过后进入与反向 WS 相同的会话语义
// （agent 发 register → 周期推 status → 收 req 回 resp）。

const tcpReadTimeout = 90 * time.Second

// StartControlListener 在 addr 上监听控制端的正向连接；stop 关闭时退出
func (c *Connector) StartControlListener(addr string, stop chan struct{}) {
	if c.cfg.Token == "" {
		log.Printf("控制监听拒绝启动：必须配置非空 token")
		return
	}
	tlsCfg, err := c.controlTLSConfig()
	if err != nil {
		log.Printf("控制监听 TLS 配置无效: %v", err)
		return
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Printf("控制监听启动失败 %s: %v", addr, err)
		return
	}
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	log.Printf("控制监听已启动（正向连接）: %s", addr)
	go func() {
		<-stop
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-stop:
				return
			default:
				continue
			}
		}
		go c.serveControlConn(conn)
	}
}

func (c *Connector) serveControlConn(conn net.Conn) {
	defer conn.Close()
	// IP 白名单：非空时只接受列表内来源，未通过者直接断开（不进握手）
	if !c.controlIPAllowed(conn.RemoteAddr()) {
		log.Printf("控制连接被拒（IP 不在白名单）: %s", conn.RemoteAddr())
		return
	}
	r := bufio.NewReaderSize(conn, 4096)
	// 握手：读一行 token
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	tokenLine, err := proto.ReadLine(r, proto.MaxTokenSize)
	if err != nil {
		return
	}
	got := trimLine(string(tokenLine))
	if c.cfg.Token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(c.cfg.Token)) != 1 {
		log.Printf("控制连接 token 无效，来自 %s", conn.RemoteAddr())
		return
	}
	log.Printf("控制端已连入（正向）: %s", conn.RemoteAddr())
	c.runTCPSession(conn, r)
}

// controlIPAllowed 校验拨号来源 IP 是否在白名单内；白名单为空则放行（仅靠 token）
func (c *Connector) controlIPAllowed(remote net.Addr) bool {
	return ipAllowed(c.cfg.ControlAllow, remote.String())
}

// ipAllowed 判断 remote（host 或 host:port）是否被白名单接受；白名单为空=放行。支持精确 IP 与 CIDR
func ipAllowed(allow []string, remote string) bool {
	if len(allow) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	rip := net.ParseIP(host)
	for _, a := range allow {
		a = trimLine(a)
		if a == "" {
			continue
		}
		if ip := net.ParseIP(a); ip != nil && rip != nil && ip.Equal(rip) {
			return true
		}
		if _, ipnet, err := net.ParseCIDR(a); err == nil && rip != nil && ipnet.Contains(rip) {
			return true
		}
	}
	return false
}

func trimLine(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

// runTCPSession 与反向 WS 的 session 同语义，但走换行 JSON
func (c *Connector) runTCPSession(conn net.Conn, r *bufio.Reader) {
	var writeMu sync.Mutex
	send := func(m *proto.Message) error {
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err = conn.Write(append(b, '\n'))
		return err
	}
	files := newControlFileClient(send)
	defer files.close()

	host, _ := os.Hostname()
	name := c.cfg.NodeName
	if name == "" {
		name = host
	}
	if err := send(&proto.Message{
		Type: proto.TypeRegister,
		Node: &proto.NodeInfo{
			ID: c.nodeID, Name: name,
			OS: runtime.GOOS, Arch: runtime.GOARCH,
			Version: Version, DataDir: c.paths.Base, IP: localIP(), ControlFiles: true,
			PreserveUpgrade: true, ExistingServices: true, WebBackups: true, BackupDelete: true,
		},
	}); err != nil {
		return
	}
	if err := c.pushStatus(send); err != nil {
		return
	}

	stopPush := make(chan struct{})
	defer close(stopPush)
	go func() {
		ticker := time.NewTicker(statusPushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopPush:
				return
			case <-ticker.C:
				if err := c.pushStatus(send); err != nil {
					conn.Close()
					return
				}
			}
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(tcpReadTimeout))
		line, err := proto.ReadLine(r, proto.MaxMessageSize)
		if err != nil {
			return
		}
		if len(line) <= 1 {
			continue
		}
		var msg proto.Message
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		if msg.Type == proto.TypeFileResponse {
			files.deliver(&msg)
			continue
		}
		if msg.Type != proto.TypeReq {
			continue
		}
		m := msg
		go func() {
			data, err := c.handle(&m, files.download)
			resp := &proto.Message{Type: proto.TypeResp, ID: m.ID}
			if err != nil {
				resp.Error = err.Error()
			} else {
				resp.OK = true
				resp.Data = data
			}
			_ = send(resp)
		}()
	}
}
