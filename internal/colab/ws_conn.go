// ws_conn.go provides a full-duplex RFC 6455 WebSocket client with Ping/Pong and fragmentation.
package colab

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

type WSConn struct {
	conn     net.Conn
	br       *bufio.Reader
	mu       sync.Mutex
	readIdle time.Duration
}

// DialWS connects and upgrades to relPath on the runtime proxy, retaining any buffered frames.
func DialWS(ctx context.Context, connInfo ConnectionInfo, relPath string) (*WSConn, error) {
	u, err := url.Parse(strings.TrimSpace(connInfo.URL))
	if err != nil {
		return nil, err
	}
	netConn, err := dialWSConn(ctx, u)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = netConn.SetDeadline(dl)
	}
	sep := "?"
	if strings.Contains(relPath, "?") {
		sep = "&"
	}
	wsPath := strings.TrimRight(u.Path, "/") + relPath + sep + "authuser=0"
	if connInfo.Token != "" {
		wsPath += "&colab-runtime-proxy-token=" + url.QueryEscape(connInfo.Token)
	}
	br := bufio.NewReader(netConn)
	if err := upgradeWS(netConn, br, u.Host, wsPath, connInfo.Token); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	_ = netConn.SetDeadline(time.Time{})
	return &WSConn{conn: netConn, br: br}, nil
}

// DialTerminalWS connects and upgrades to /terminals/websocket/<termName> retaining any buffered frames.
func DialTerminalWS(ctx context.Context, connInfo ConnectionInfo, termName string) (*WSConn, error) {
	return DialWS(ctx, connInfo, "/terminals/websocket/"+url.PathEscape(termName))
}

// SetReadIdle refreshes the underlying read deadline before each frame (including Ping/Pong).
func (c *WSConn) SetReadIdle(d time.Duration) {
	c.mu.Lock()
	c.readIdle = d
	c.mu.Unlock()
	if d > 0 {
		_ = c.conn.SetReadDeadline(time.Now().Add(d))
	} else {
		_ = c.conn.SetReadDeadline(time.Time{})
	}
}

// StartPingLoop sends periodic WebSocket Ping frames until done closes or a write fails.
func (c *WSConn) StartPingLoop(done <-chan struct{}, interval time.Duration) {
	if interval <= 0 {
		return
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			if c.WritePing([]byte("keepalive")) != nil {
				return
			}
		}
	}
}

// ReadText reads the next complete text or binary WebSocket message, handling Ping/Pong and Close frames.
func (c *WSConn) ReadText() ([]byte, error) {
	var frag []byte
	for {
		c.mu.Lock()
		idle := c.readIdle
		c.mu.Unlock()
		if idle > 0 {
			_ = c.conn.SetReadDeadline(time.Now().Add(idle))
		}
		fin, op, payload, err := readWSFrame(c.br)
		if err != nil {
			return nil, err
		}
		switch op {
		case 0x8:
			return nil, io.EOF
		case 0x9:
			if err := c.writeFrame(0x8A, payload); err != nil {
				return nil, err
			}
		case 0xA:
			continue
		case 0x0, 0x1, 0x2:
			frag = append(frag, payload...)
			if fin {
				return frag, nil
			}
		default:
			return nil, fmt.Errorf("unsupported websocket opcode 0x%x", op)
		}
	}
}

// WriteText sends a masked WebSocket text frame safely across goroutines.
func (c *WSConn) WriteText(payload []byte) error {
	return c.writeFrame(0x81, payload)
}

// WritePing sends a masked WebSocket ping frame safely across goroutines.
func (c *WSConn) WritePing(payload []byte) error {
	return c.writeFrame(0x89, payload)
}

// WriteClose sends a masked WebSocket close frame safely across goroutines.
func (c *WSConn) WriteClose() error {
	return c.writeFrame(0x88, nil)
}

// Close closes the underlying WebSocket network connection.
func (c *WSConn) Close() error {
	return c.conn.Close()
}

func (c *WSConn) writeFrame(opcode byte, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return writeMaskedFrame(c.conn, opcode, payload)
}

func readWSFrame(br *bufio.Reader) (fin bool, op byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = (hdr[0] & 0x80) != 0
	op = hdr[0] & 0x0f
	masked := (hdr[1] & 0x80) != 0
	n := uint64(hdr[1] & 0x7f)
	if n == 126 {
		var ext uint16
		if err = binary.Read(br, binary.BigEndian, &ext); err != nil {
			return false, 0, nil, err
		}
		n = uint64(ext)
	} else if n == 127 {
		if err = binary.Read(br, binary.BigEndian, &n); err != nil {
			return false, 0, nil, err
		}
	}
	if n > 16<<20 {
		return false, 0, nil, fmt.Errorf("websocket frame too large (%d bytes)", n)
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload = make([]byte, int(n))
	if _, err = io.ReadFull(br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, op, payload, nil
}
