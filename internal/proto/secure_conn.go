package proto

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"

	"golang.org/x/crypto/nacl/secretbox"
)

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func NewBufferedConn(conn net.Conn, reader *bufio.Reader) net.Conn {
	return &bufferedConn{Conn: conn, reader: reader}
}

const secureRecordPlainLimit = 1 << 20

type SecureConn struct {
	net.Conn
	readMu        sync.Mutex
	writeMu       sync.Mutex
	readKey       [32]byte
	writeKey      [32]byte
	readPrefix    [16]byte
	writePrefix   [16]byte
	readSequence  uint64
	writeSequence uint64
	readBuffer    []byte
}

func secureRecordMaterial(master [32]byte, label string) ([32]byte, [16]byte) {
	mac := hmac.New(sha256.New, master[:])
	_, _ = mac.Write([]byte("jarpilot-control-record-v1\x00" + label))
	sum := mac.Sum(nil)
	var key [32]byte
	copy(key[:], sum)
	mac = hmac.New(sha256.New, master[:])
	_, _ = mac.Write([]byte("jarpilot-control-nonce-v1\x00" + label))
	sum = mac.Sum(nil)
	var prefix [16]byte
	copy(prefix[:], sum[:16])
	return key, prefix
}

func NewSecureConn(conn net.Conn, master [32]byte, client bool) *SecureConn {
	toServer, toServerPrefix := secureRecordMaterial(master, "client-to-server")
	toClient, toClientPrefix := secureRecordMaterial(master, "server-to-client")
	c := &SecureConn{Conn: conn}
	if client {
		c.writeKey, c.writePrefix = toServer, toServerPrefix
		c.readKey, c.readPrefix = toClient, toClientPrefix
	} else {
		c.writeKey, c.writePrefix = toClient, toClientPrefix
		c.readKey, c.readPrefix = toServer, toServerPrefix
	}
	return c
}

func (c *SecureConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > secureRecordPlainLimit {
			chunk = chunk[:secureRecordPlainLimit]
		}
		var nonce [24]byte
		copy(nonce[:16], c.writePrefix[:])
		binary.LittleEndian.PutUint64(nonce[16:], c.writeSequence)
		c.writeSequence++
		ciphertext := secretbox.Seal(nil, chunk, &nonce, &c.writeKey)
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(len(ciphertext)))
		if err := writeSecureBytes(c.Conn, header[:]); err != nil {
			return written, err
		}
		if err := writeSecureBytes(c.Conn, ciphertext); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

func writeSecureBytes(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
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

func (c *SecureConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for len(c.readBuffer) == 0 {
		var header [4]byte
		if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
			return 0, err
		}
		length := binary.BigEndian.Uint32(header[:])
		if length < secretbox.Overhead || length > secureRecordPlainLimit+secretbox.Overhead {
			return 0, fmt.Errorf("加密控制分块长度无效")
		}
		ciphertext := make([]byte, length)
		if _, err := io.ReadFull(c.Conn, ciphertext); err != nil {
			return 0, err
		}
		var nonce [24]byte
		copy(nonce[:16], c.readPrefix[:])
		binary.LittleEndian.PutUint64(nonce[16:], c.readSequence)
		c.readSequence++
		plain, ok := secretbox.Open(nil, ciphertext, &nonce, &c.readKey)
		if !ok {
			return 0, fmt.Errorf("加密控制分块认证失败")
		}
		c.readBuffer = plain
	}
	n := copy(p, c.readBuffer)
	c.readBuffer = c.readBuffer[n:]
	return n, nil
}

var _ net.Conn = (*SecureConn)(nil)
