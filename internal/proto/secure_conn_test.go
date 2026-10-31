package proto

import (
	"bytes"
	"io"
	"net"
	"testing"
)

type secureRecordingConn struct {
	net.Conn
	wire bytes.Buffer
}

func (c *secureRecordingConn) Write(p []byte) (int, error) {
	c.wire.Write(p)
	return c.Conn.Write(p)
}

func TestSecureConnRoundTripAndWireConfidentiality(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	var key [32]byte
	copy(key[:], []byte("test session key for record layer"))
	recorded := &secureRecordingConn{Conn: left}
	client := NewSecureConn(recorded, key, true)
	server := NewSecureConn(right, key, false)
	payload := bytes.Repeat([]byte("private file chunk\n"), 75000)
	done := make(chan error, 1)
	go func() {
		_, err := client.Write(payload)
		done <- err
	}()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(server, got); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) || bytes.Contains(recorded.wire.Bytes(), []byte("private file chunk")) {
		t.Fatal("加密连接未正确还原明文，或网络记录泄露了明文")
	}
}
