package agent

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"jarpilot/internal/proto"
)

var errLegacyControlServer = errors.New("控制端尚不支持 HMAC WebSocket")

func (c *Connector) sessionSecure(url string) error {
	header := http.Header{}
	header.Set("X-JarPilot-Auth", "hmac-v1")
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	if strings.HasPrefix(url, "wss://") {
		cfg, err := c.tlsConfig()
		if err != nil {
			return err
		}
		dialer.TLSClientConfig = cfg
	}
	ws, response, err := dialer.Dial(url, header)
	if err != nil {
		if response != nil && response.StatusCode == http.StatusUnauthorized {
			return errLegacyControlServer
		}
		return fmt.Errorf("连接 %s 失败: %w", url, err)
	}
	defer ws.Close()
	ws.SetReadLimit(proto.MaxMessageSize + 4096)
	stream := proto.NewWSStreamConn(ws)
	_ = stream.SetDeadline(time.Now().Add(15 * time.Second))
	reader, key, err := proto.TCPClientAuthWithKey(stream, c.cfg.Token)
	if err != nil {
		return err
	}
	_ = stream.SetDeadline(time.Time{})
	log.Printf("已连接控制端 %s（应用层加密准备中，node_id=%s）", url, c.nodeID)
	c.runTCPSession(stream, bufio.NewReaderSize(proto.NewBufferedConn(stream, reader), 4096), key, true, true)
	return fmt.Errorf("加密控制连接已断开")
}
