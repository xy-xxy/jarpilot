package proto

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"

	"golang.org/x/crypto/hkdf"
)

// These helpers use the existing AUTH/1 wire protocol, so older peers can
// still connect. New peers also derive an authenticated, fresh record key.
func TCPClientAuthWithKey(conn net.Conn, token string) (*bufio.Reader, [32]byte, error) {
	var empty [32]byte
	if token == "" {
		return nil, empty, fmt.Errorf("正向连接必须配置非空 token")
	}
	r := bufio.NewReaderSize(conn, 4096)
	clientNonce, err := randomTCPAuthNonce()
	if err != nil {
		return nil, empty, err
	}
	if err := writeTCPAuthLine(conn, "HELLO", base64.RawURLEncoding.EncodeToString(clientNonce)); err != nil {
		return nil, empty, err
	}
	fields, err := readTCPAuthLine(r)
	if err != nil {
		return nil, empty, err
	}
	if len(fields) != 5 || fields[3] != "CHALLENGE" {
		return nil, empty, fmt.Errorf("正向认证挑战格式无效")
	}
	serverNonce, err := decodeTCPAuthNonce(fields[4])
	if err != nil {
		return nil, empty, err
	}
	if err := writeTCPAuthLine(conn, "PROOF", "controller", tcpAuthMAC(token, "controller", clientNonce, serverNonce)); err != nil {
		return nil, empty, err
	}
	fields, err = readTCPAuthLine(r)
	if err != nil {
		return nil, empty, err
	}
	if len(fields) != 6 || fields[3] != "PROOF" || fields[4] != "agent" {
		return nil, empty, fmt.Errorf("Agent 正向认证响应无效")
	}
	got, err := hex.DecodeString(fields[5])
	want, wantErr := hex.DecodeString(tcpAuthMAC(token, "agent", clientNonce, serverNonce))
	if err != nil || wantErr != nil || !hmac.Equal(got, want) {
		return nil, empty, fmt.Errorf("Agent 正向认证失败：Token 不匹配")
	}
	key, err := deriveControlSessionKey(token, clientNonce, serverNonce)
	return r, key, err
}

func TCPServerAuthWithKey(conn net.Conn, r *bufio.Reader, token string) ([32]byte, error) {
	var empty [32]byte
	if token == "" {
		return empty, fmt.Errorf("正向连接必须配置非空 token")
	}
	fields, err := readTCPAuthLine(r)
	if err != nil {
		return empty, err
	}
	if len(fields) != 5 || fields[3] != "HELLO" {
		return empty, fmt.Errorf("控制端认证握手版本不兼容或格式无效")
	}
	clientNonce, err := decodeTCPAuthNonce(fields[4])
	if err != nil {
		return empty, err
	}
	serverNonce, err := randomTCPAuthNonce()
	if err != nil {
		return empty, err
	}
	if err := writeTCPAuthLine(conn, "CHALLENGE", base64.RawURLEncoding.EncodeToString(serverNonce)); err != nil {
		return empty, err
	}
	fields, err = readTCPAuthLine(r)
	if err != nil {
		return empty, err
	}
	if len(fields) != 6 || fields[3] != "PROOF" || fields[4] != "controller" {
		return empty, fmt.Errorf("控制端认证证明格式无效")
	}
	got, err := hex.DecodeString(fields[5])
	want, wantErr := hex.DecodeString(tcpAuthMAC(token, "controller", clientNonce, serverNonce))
	if err != nil || wantErr != nil || !hmac.Equal(got, want) {
		return empty, fmt.Errorf("控制端 Token 无效")
	}
	if err := writeTCPAuthLine(conn, "PROOF", "agent", tcpAuthMAC(token, "agent", clientNonce, serverNonce)); err != nil {
		return empty, err
	}
	return deriveControlSessionKey(token, clientNonce, serverNonce)
}

func deriveControlSessionKey(token string, clientNonce, serverNonce []byte) ([32]byte, error) {
	salt := append(append([]byte(nil), clientNonce...), serverNonce...)
	reader := hkdf.New(sha256.New, []byte(token), salt, []byte("jarpilot/control/session/v1"))
	var key [32]byte
	_, err := io.ReadFull(reader, key[:])
	return key, err
}

func SecureAckMAC(key [32]byte) string {
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte("jarpilot/control/secure-ack/v1"))
	return hex.EncodeToString(mac.Sum(nil))
}
