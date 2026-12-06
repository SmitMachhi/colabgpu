// ws_conn.go provides a full-duplex RFC 6455 terminal WebSocket client with Ping/Pong and fragmentation.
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
)

type WSConn struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

// DialTerminalWS connects and upgrades to /terminals/websocket/<termName> retaining any buffered frames.
func DialTerminalWS(ctx context.Context, connInfo ConnectionInfo, termName string) (*WSConn, error) {
	u, err := url.Parse(strings.TrimSpace(connInfo.URL))
	if err != nil {
		return nil, err
	}
	netConn, err := dialWSConn(ctx, u)
	if err != nil {
		return nil, err
	}
	wsPath := strings.TrimRight(u.Path, "/") + "/terminals/websocket/" + url.PathEscape(termName) + "?authuser=0"
	if connInfo.Token != "" {
		wsPath += "&colab-runtime-proxy-token=" + url.QueryEscape(connInfo.Token)
	}
	br := bufio.NewReader(netConn)
	if err := upgradeWS(netConn, br, u.Host, wsPath, connInfo.Token); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	return &WSConn{conn: netConn, br: br}, nil
}

// ReadText reads the next complete text or binary WebSocket message, handling Ping/Pong and Close frames.
func (c *WSConn) ReadText() ([]byte, error) {
	var frag []byte
	for {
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
