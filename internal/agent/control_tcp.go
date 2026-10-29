package agent

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

// 正向连接（控制端拨号连 agent）：TCP + 换行分隔 JSON。
// 握手：双方用共享 token 和随机数交换 HMAC 证明，不在 TCP 握手中发送 token；
// 认证后进入与反向 WS 相同的会话语义。
// （agent 发 register → 周期推 status → 收 req 回 resp）。

const tcpReadTimeout = 90 * time.Second

// prepareControlListener validates and binds synchronously so Program.Start
// cannot report success while the requested control port is unavailable.
func (c *Connector) prepareControlListener(addr string) (net.Listener, error) {
	if c.cfg.Token == "" {
		return nil, fmt.Errorf("控制监听必须配置非空 token")
	}
	tlsCfg, err := c.controlTLSConfig()
	if err != nil {
		return nil, fmt.Errorf("控制监听 TLS 配置无效: %w", err)
	}
	if externallyBound(addr) {
		if tlsCfg == nil {
			log.Printf("安全警告：正向控制监听 %s 未启用 TLS，认证后控制数据仍为明文；请仅用于可信内网", addr)
		}
		if len(c.cfg.ControlAllow) == 0 {
			log.Printf("控制监听未配置来源白名单：将仅依赖 Token 认证；可变来源 IP 场景可保持此设置")
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("控制监听启动失败 %s: %w", addr, err)
	}
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	return ln, nil
}

// ServeControlListener accepts connections on a listener already bound during
// startup. Stop closes the listener and ends the accept loop.
func (c *Connector) ServeControlListener(ln net.Listener, stop <-chan struct{}) {
	log.Printf("控制监听已启动（正向连接）: %s", ln.Addr())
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

func externallyBound(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" || host == "*" {
		return true
	}
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip == nil || !ip.IsLoopback()
}

func (c *Connector) serveControlConn(conn net.Conn) {
	defer conn.Close()
	// IP 白名单：非空时只接受列表内来源，未通过者直接断开（不进握手）
	if !c.controlIPAllowed(conn.RemoteAddr()) {
		log.Printf("控制连接被拒（IP 不在白名单）: %s", conn.RemoteAddr())
		return
	}
	r := bufio.NewReaderSize(conn, 4096)
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if err := proto.TCPServerAuth(conn, r, c.cfg.Token); err != nil {
		log.Printf("控制连接 HMAC 认证失败，来自 %s: %v", conn.RemoteAddr(), err)
		return
	}
	_ = conn.SetDeadline(time.Time{})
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
			PreserveUpgrade: true, ExistingServices: true, ManagedProcesses: true, StartDependencies: true, WebBackups: true, WebDirNotes: true, WebRollback: true, BackupDelete: true, BackupNotes: true, DBData: true, MachineReboot: true, RebootControl: true, FileManage: true, FileDownload: true, FrontendOnly: true, NginxDirManage: true, NginxFileRename: true, LatencyProbe: true, JarPreflight: true, SafeDeploy: true, NacosInstall: true, NacosManage: true, BinaryServiceInstall: true, ServiceConsole: true, CrestConsole: true, JdkCertImport: true, MachineEnv: true, SystemTime: true, TerminalExec: true,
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
