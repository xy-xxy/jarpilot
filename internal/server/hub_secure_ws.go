package server

import (
	"bufio"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"jarpilot/internal/proto"
)

func (h *Hub) handleSecureAgentWS(ws *websocket.Conn, request *http.Request) {
	stream := proto.NewWSStreamConn(ws)
	_ = stream.SetDeadline(time.Now().Add(15 * time.Second))
	reader := bufio.NewReaderSize(stream, 4096)
	key, err := proto.TCPServerAuthWithKey(stream, reader, h.token)
	if err != nil {
		log.Printf("Agent WebSocket HMAC 认证失败，来自 %s: %v", request.RemoteAddr, err)
		return
	}
	line, err := proto.ReadLine(reader, proto.MaxMessageSize)
	var reg proto.Message
	if err != nil || json.Unmarshal(line, &reg) != nil || reg.Type != proto.TypeRegister || reg.Node == nil || reg.Node.ID == "" || !reg.Node.EncryptedControl {
		log.Printf("Agent 加密注册消息无效，来自 %s", request.RemoteAddr)
		return
	}
	ack, _ := json.Marshal(proto.Message{Type: proto.TypeSecureAck, Proof: proto.SecureAckMAC(key)})
	if _, err := stream.Write(append(ack, '\n')); err != nil {
		return
	}
	secureConn := proto.NewSecureConn(proto.NewBufferedConn(stream, reader), key, false)
	_ = secureConn.SetDeadline(time.Time{})
	secureReader := bufio.NewReaderSize(secureConn, 4096)
	conn := &agentConn{pending: make(map[string]chan *proto.Message)}
	conn.writeFn = func(m *proto.Message) error {
		data, err := json.Marshal(m)
		if err != nil {
			return err
		}
		_ = secureConn.SetWriteDeadline(time.Now().Add(controlWriteTimeout(m)))
		_, err = secureConn.Write(append(data, '\n'))
		return err
	}
	conn.closeFn = func() { _ = secureConn.Close() }
	rip := request.RemoteAddr
	if host, _, err := net.SplitHostPort(rip); err == nil {
		rip = host
	}
	cleanup := h.registerConn(*reg.Node, conn, rip)
	defer cleanup()
	stopPing := make(chan struct{})
	defer close(stopPing)
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopPing:
				return
			case <-ticker.C:
				conn.writeMu.Lock()
				err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
				conn.writeMu.Unlock()
				if err != nil {
					_ = ws.Close()
					return
				}
			}
		}
	}()
	h.dispatchLoop(reg.Node.ID, conn, func() (*proto.Message, error) {
		_ = secureConn.SetReadDeadline(time.Now().Add(serverReadTimeout))
		line, err := proto.ReadLine(secureReader, proto.MaxMessageSize)
		if err != nil {
			return nil, err
		}
		var msg proto.Message
		if err := json.Unmarshal(line, &msg); err != nil {
			return nil, err
		}
		return &msg, nil
	})
}
