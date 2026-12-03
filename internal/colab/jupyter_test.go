package colab

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPortProxyURL(t *testing.T) {
	got, err := PortProxyURL("https://8080-m-s-abc123.us-central1.prod.colab.dev/", 8000)
	if err != nil || got != "https://8000-m-s-abc123.us-central1.prod.colab.dev/" {
		t.Fatalf("PortProxyURL = (%q, %v)", got, err)
	}
	keep, err := PortProxyURL("http://127.0.0.1:45123", 8000)
	if err != nil || keep != "http://127.0.0.1:45123" {
		t.Fatalf("PortProxyURL loopback = (%q, %v)", keep, err)
	}
	if _, err := PortProxyURL("not-a-url", 8000); err == nil {
		t.Fatal("expected error for invalid URL")
	}
}

func TestBootstrapModelViaJupyterTerminal(t *testing.T) {
	var termToken, wsHeaderTok, wsQueryTok string
	var wsMsgs []string
	readyHits := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/terminals":
			termToken = r.Header.Get("X-Colab-Runtime-Proxy-Token")
			_, _ = io.WriteString(w, `{"name":"1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/terminals/websocket/1":
			wsHeaderTok = r.Header.Get("X-Colab-Runtime-Proxy-Token")
			wsQueryTok = r.URL.Query().Get("colab-runtime-proxy-token")
			accept := wsAcceptKey(r.Header.Get("Sec-WebSocket-Key"))
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("ResponseWriter does not implement http.Hijacker")
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Fatalf("hijack err: %v", err)
			}
			defer conn.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
			_ = rw.Flush()
			for {
				opcode, msg, err := readMaskedFrame(rw)
				if err != nil || opcode == 0x8 {
					return
				}
				if opcode == 0x1 {
					wsMsgs = append(wsMsgs, string(msg))
				}
			}
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			readyHits++
			if readyHits < 3 {
				http.Error(w, "starting", http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"qwen3"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	conn := ConnectionInfo{URL: srv.URL, Token: "px-tok-99"}
	cfg := BootstrapConfig{HTTP: srv.Client(), PollInterval: 5 * time.Millisecond, RemotePort: 8000}
	if err := BootstrapModel(context.Background(), conn, "vllm serve foo --host 127.0.0.1 --port 8000", cfg); err != nil {
		t.Fatalf("BootstrapModel err: %v", err)
	}
	if termToken != "px-tok-99" || wsHeaderTok != "px-tok-99" || wsQueryTok != "px-tok-99" {
		t.Fatalf("proxy tokens mismatch: term=%q hdr=%q qry=%q", termToken, wsHeaderTok, wsQueryTok)
	}
	if len(wsMsgs) != 1 || readyHits != 3 {
		t.Fatalf("wsMsgs=%v readyHits=%d", wsMsgs, readyHits)
	}
	var tuple []string
	if err := json.Unmarshal([]byte(wsMsgs[0]), &tuple); err != nil || len(tuple) != 2 || tuple[0] != "stdin" || !strings.Contains(tuple[1], "vllm serve foo") {
		t.Fatalf("unexpected terminal payload: %q err=%v", wsMsgs[0], err)
	}
}

func readMaskedFrame(r io.Reader) (byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := int(h[1] & 0x7f)
	if n == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		n = int(binary.BigEndian.Uint16(ext[:]))
	}
	var mask [4]byte
	if _, err := io.ReadFull(r, mask[:]); err != nil {
		return 0, nil, err
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	for i := range buf {
		buf[i] ^= mask[i%4]
	}
	return h[0] & 0x0f, buf, nil
}
