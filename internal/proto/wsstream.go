package proto

import (
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// WSStreamConn carries the existing newline-delimited TCP control protocol
// over WebSocket binary messages. Each Write is one frame; Read spans frames.
type WSStreamConn struct {
	WS      *websocket.Conn
	reader  io.Reader
	readMu  sync.Mutex
	writeMu sync.Mutex
}

func NewWSStreamConn(ws *websocket.Conn) *WSStreamConn { return &WSStreamConn{WS: ws} }

func (c *WSStreamConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for {
		if c.reader == nil {
			_, reader, err := c.WS.NextReader()
			if err != nil {
				return 0, err
			}
			c.reader = reader
		}
		n, err := c.reader.Read(p)
		if err == io.EOF {
			c.reader = nil
			if n == 0 {
				continue
			}
			return n, nil
		}
		return n, err
	}
}

func (c *WSStreamConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	w, err := c.WS.NextWriter(websocket.BinaryMessage)
	if err != nil {
		return 0, err
	}
	n, err := w.Write(p)
	if closeErr := w.Close(); err == nil {
		err = closeErr
	}
	return n, err
}

func (c *WSStreamConn) Close() error         { return c.WS.Close() }
func (c *WSStreamConn) LocalAddr() net.Addr  { return c.WS.UnderlyingConn().LocalAddr() }
func (c *WSStreamConn) RemoteAddr() net.Addr { return c.WS.UnderlyingConn().RemoteAddr() }
func (c *WSStreamConn) SetDeadline(t time.Time) error {
	if err := c.WS.SetReadDeadline(t); err != nil {
		return err
	}
	return c.WS.SetWriteDeadline(t)
}
func (c *WSStreamConn) SetReadDeadline(t time.Time) error  { return c.WS.SetReadDeadline(t) }
func (c *WSStreamConn) SetWriteDeadline(t time.Time) error { return c.WS.SetWriteDeadline(t) }
