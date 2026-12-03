// ws.go implements minimal RFC 6455 WebSocket client handshakes and masked frames using Go stdlib only.
package colab

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func sendTerminalFrame(ctx context.Context, connInfo ConnectionInfo, termName string, payload []byte) error {
	u, err := url.Parse(strings.TrimSpace(connInfo.URL))
	if err != nil {
		return err
	}
	netConn, err := dialWSConn(ctx, u)
	if err != nil {
		return err
	}
	defer netConn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = netConn.SetDeadline(dl)
	}
	if err := upgradeWS(netConn, u, termName, connInfo.Token); err != nil {
		return err
	}
	if err := writeMaskedFrame(netConn, 0x81, payload); err != nil {
		return err
	}
	select {
	case <-time.After(150 * time.Millisecond):
	case <-ctx.Done():
		return ctx.Err()
	}
	return writeMaskedFrame(netConn, 0x88, nil)
}

func dialWSConn(ctx context.Context, u *url.URL) (net.Conn, error) {
	addr := u.Host
	if !strings.Contains(addr, ":") {
		if u.Scheme == "https" {
			addr += ":443"
		} else {
			addr += ":80"
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	if u.Scheme == "https" {
		return (&tls.Dialer{NetDialer: d}).DialContext(ctx, "tcp", addr)
	}
	return d.DialContext(ctx, "tcp", addr)
}

func upgradeWS(c net.Conn, u *url.URL, termName, token string) error {
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	wsPath := strings.TrimRight(u.Path, "/") + "/terminals/websocket/" + url.PathEscape(termName)
	if token != "" {
		wsPath += "?colab-runtime-proxy-token=" + url.QueryEscape(token)
	}
	reqStr := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n",
		wsPath, u.Host, key,
	)
	if token != "" {
		reqStr += "X-Colab-Runtime-Proxy-Token: " + token + "\r\n"
	}
	if _, err := io.WriteString(c, reqStr+"\r\n"); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodGet})
	if err != nil {
		return fmt.Errorf("websocket handshake: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != wsAcceptKey(key) {
		return fmt.Errorf("unexpected websocket upgrade response HTTP %d", resp.StatusCode)
	}
	return nil
}

func wsAcceptKey(key string) string {
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h[:])
}

func writeMaskedFrame(w io.Writer, opcode byte, payload []byte) error {
	var hdr [14]byte
	hdr[0] = opcode
	n, hlen := len(payload), 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n)
	case n < 65536:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hlen = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hlen = 10
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	copy(hdr[hlen:hlen+4], mask[:])
	buf := make([]byte, hlen+4+n)
	copy(buf, hdr[:hlen+4])
	for i := 0; i < n; i++ {
		buf[hlen+4+i] = payload[i] ^ mask[i%4]
	}
	_, err := w.Write(buf)
	return err
}
