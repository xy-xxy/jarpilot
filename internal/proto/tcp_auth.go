package proto

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strings"
)

const tcpAuthLineLimit = 256

// TCPClientAuth authenticates a controller to an Agent with mutual, fresh HMAC
// proofs. The shared secret is never sent on the wire. It returns the reader
// used during the handshake so any buffered bytes are preserved.
func TCPClientAuth(conn net.Conn, token string) (*bufio.Reader, error) {
	if token == "" {
		return nil, fmt.Errorf("正向连接必须配置非空 token")
	}
	r := bufio.NewReaderSize(conn, 4096)
	clientNonce, err := randomTCPAuthNonce()
	if err != nil {
		return nil, err
	}
	if err := writeTCPAuthLine(conn, "HELLO", base64.RawURLEncoding.EncodeToString(clientNonce)); err != nil {
		return nil, err
	}
	fields, err := readTCPAuthLine(r)
	if err != nil {
		return nil, err
	}
	if len(fields) != 5 || fields[3] != "CHALLENGE" {
		return nil, fmt.Errorf("正向认证挑战格式无效")
	}
	serverNonce, err := decodeTCPAuthNonce(fields[4])
	if err != nil {
		return nil, err
	}
	if err := writeTCPAuthLine(conn, "PROOF", "controller", tcpAuthMAC(token, "controller", clientNonce, serverNonce)); err != nil {
		return nil, err
	}
	fields, err = readTCPAuthLine(r)
	if err != nil {
		return nil, err
	}
	if len(fields) != 6 || fields[3] != "PROOF" || fields[4] != "agent" {
		return nil, fmt.Errorf("Agent 正向认证响应无效")
	}
	got, err := hex.DecodeString(fields[5])
	want, wantErr := hex.DecodeString(tcpAuthMAC(token, "agent", clientNonce, serverNonce))
	if err != nil || wantErr != nil || !hmac.Equal(got, want) {
		return nil, fmt.Errorf("Agent 正向认证失败：Token 不匹配")
	}
	return r, nil
}

// TCPServerAuth verifies the controller's proof and proves the Agent knows
// the same shared secret. Both parties contribute a fresh nonce to prevent
// replaying a captured authentication exchange.
func TCPServerAuth(conn net.Conn, r *bufio.Reader, token string) error {
	if token == "" {
		return fmt.Errorf("正向连接必须配置非空 token")
	}
	fields, err := readTCPAuthLine(r)
	if err != nil {
		return err
	}
	if len(fields) != 5 || fields[3] != "HELLO" {
		return fmt.Errorf("控制端认证握手版本不兼容或格式无效")
	}
	clientNonce, err := decodeTCPAuthNonce(fields[4])
	if err != nil {
		return err
	}
	serverNonce, err := randomTCPAuthNonce()
	if err != nil {
		return err
	}
	if err := writeTCPAuthLine(conn, "CHALLENGE", base64.RawURLEncoding.EncodeToString(serverNonce)); err != nil {
		return err
	}
	fields, err = readTCPAuthLine(r)
	if err != nil {
		return err
	}
	if len(fields) != 6 || fields[3] != "PROOF" || fields[4] != "controller" {
		return fmt.Errorf("控制端认证证明格式无效")
	}
	got, err := hex.DecodeString(fields[5])
	want, wantErr := hex.DecodeString(tcpAuthMAC(token, "controller", clientNonce, serverNonce))
	if err != nil || wantErr != nil || !hmac.Equal(got, want) {
		return fmt.Errorf("控制端 Token 无效")
	}
	return writeTCPAuthLine(conn, "PROOF", "agent", tcpAuthMAC(token, "agent", clientNonce, serverNonce))
}

func randomTCPAuthNonce() ([]byte, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return nonce, nil
}

func decodeTCPAuthNonce(encoded string) ([]byte, error) {
	nonce, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(nonce) != 32 {
		return nil, fmt.Errorf("正向认证随机数无效")
	}
	return nonce, nil
}

func tcpAuthMAC(token, role string, clientNonce, serverNonce []byte) string {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte("jarpilot/tcp-auth/v1\x00" + role + "\x00"))
	_, _ = mac.Write(clientNonce)
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write(serverNonce)
	return hex.EncodeToString(mac.Sum(nil))
}

func writeTCPAuthLine(conn net.Conn, fields ...string) error {
	line := "JARPILOT TCP AUTH/1 " + strings.Join(fields, " ") + "\n"
	if len(line) > tcpAuthLineLimit {
		return fmt.Errorf("正向认证消息过长")
	}
	data := []byte(line)
	for len(data) > 0 {
		n, err := conn.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func readTCPAuthLine(r *bufio.Reader) ([]string, error) {
	line, err := ReadLine(r, tcpAuthLineLimit)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(strings.TrimSpace(string(line)))
	if len(fields) < 4 || fields[0] != "JARPILOT" || fields[1] != "TCP" || fields[2] != "AUTH/1" {
		return nil, fmt.Errorf("正向认证握手版本不兼容或格式无效")
	}
	return fields, nil
}
