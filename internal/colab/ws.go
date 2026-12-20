// ws.go implements minimal RFC 6455 WebSocket handshakes and masked client frames via stdlib.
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
	wsPath := "/terminals/websocket/" + url.PathEscape(termName)
	return sendWSFrame(ctx, connInfo, wsPath, payload)
}

func sendWSFrame(ctx context.Context, connInfo ConnectionInfo, relPath string, payload []byte) error {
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
	wsPath := strings.TrimRight(u.Path, "/") + relPath + "?authuser=0"
	if connInfo.Token != "" {
		wsPath += "&colab-runtime-proxy-token=" + url.QueryEscape(connInfo.Token)
	}
	br := bufio.NewReader(netConn)
	if err := upgradeWS(netConn, br, u.Host, wsPath, connInfo.Token); err != nil {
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
	hostPort := u.Host
	if !strings.Contains(hostPort, ":") {
		if u.Scheme == "https" {
			hostPort += ":443"
		} else {
			hostPort += ":80"
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var conn net.Conn
	var err error
	if proxyURL, perr := http.ProxyFromEnvironment(&http.Request{URL: u}); perr == nil && proxyURL != nil {
		conn, err = dialViaHTTPProxy(ctx, d, proxyURL.Host, hostPort)
	} else {
		conn, err = d.DialContext(ctx, "tcp", hostPort)
	}
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		tc := tls.Client(conn, envTLSConfig(u.Hostname()))
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		return tc, nil
	}
	return conn, nil
}

func dialViaHTTPProxy(ctx context.Context, d *net.Dialer, proxyHost, targetHostPort string) (net.Conn, error) {
	conn, err := d.DialContext(ctx, "tcp", proxyHost)
	if err != nil {
		return nil, err
	}
	reqStr := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetHostPort, targetHostPort)
	if _, err := io.WriteString(conn, reqStr); err != nil {
		conn.Close()
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy CONNECT: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("proxy CONNECT HTTP %d", resp.StatusCode)
	}
	return conn, nil
}

func upgradeWS(c net.Conn, br *bufio.Reader, host, wsPath, token string) error {
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	reqStr := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: colabgpu\r\nX-Colab-Client-Agent: colab-cli\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n",
		wsPath, host, key,
	)
	if token != "" {
		reqStr += "X-Colab-Runtime-Proxy-Token: " + token + "\r\n"
	}
	if _, err := io.WriteString(c, reqStr+"\r\n"); err != nil {
		return err
	}
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		return fmt.Errorf("websocket handshake: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != wsAcceptKey(key) {
		msg := strings.TrimSpace(string(body))
		if resp.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(msg), "websocket") {
			return fmt.Errorf("websocket HTTP 403 (%s) — check HTTPS_PROXY/firewall restrictions", msg)
		}
		return fmt.Errorf("unexpected websocket response HTTP %d: %s", resp.StatusCode, msg)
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
