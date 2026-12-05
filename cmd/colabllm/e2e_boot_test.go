package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SmitMachhi/colabllm/internal/colab"
)

func TestE2EFullBootWebSocketTelemetryAndPQC(t *testing.T) {
	cli := buildCLI(t)
	var mu sync.Mutex
	var stdinGot string
	var polls int

	srv := startMockColabRuntimeServer(t, &mu, &stdinGot, &polls)
	rModel, bootCmd := colab.BuildBootCommand("Qwen/Qwen2.5-1.5B-Instruct-GGUF", "", 0)

	var events []colab.BootEvent
	rt := colab.Runtime{
		Name: "projects/p/runtimes/r-e2e",
		ConnectionInfo: colab.ConnectionInfo{
			URL: srv.URL, Token: "rt-tok", ExpireTime: time.Now().Add(time.Hour).Format(time.RFC3339),
		},
	}
	subpath, err := colab.Bootstrap(context.Background(), rt.ConnectionInfo, bootCmd, colab.BootConfig{
		HTTP: srv.Client(), PollInterval: 10 * time.Millisecond, RemotePort: 8000,
		OnEvent: func(ev colab.BootEvent) { events = append(events, ev) },
	})
	if err != nil || !subpath {
		t.Fatalf("Bootstrap = (%v, %v)", subpath, err)
	}
	assertBootFrameDecoded(t, &mu, &stdinGot, events)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seed := colab.ProxyInfo{
		Model: "Qwen/Qwen2.5-1.5B-Instruct-GGUF", RemoteModel: rModel, GPU: "T4", Shape: "SHAPE_HIGHMEM",
		RuntimeName: rt.Name, UseSubpathProxy: subpath, StartedAt: time.Now(),
	}
	info, err := colab.StartProxy(ctx, nil, rt, seed, cli.stateDir(), 0, time.Minute, time.Minute, cancel)
	if err != nil {
		t.Fatalf("StartProxy: %v", err)
	}
	port := strings.TrimPrefix(info.LocalURL, "https://127.0.0.1:")
	if out, code := cli.run("", info.Model, "--port", port, "Say PONG"); code != 0 || !strings.Contains(out, "PONG") {
		t.Fatalf("live binary PQC chat failed: (%d, %q)", code, out)
	}
	if out, code := cli.run("", "stop", "--port", port); code != 0 || !strings.Contains(out, "Stopped") {
		t.Fatalf("stop failed: (%d, %q)", code, out)
	}
}

func assertBootFrameDecoded(t *testing.T, mu *sync.Mutex, stdinGot *string, events []colab.BootEvent) {
	t.Helper()
	mu.Lock()
	raw := *stdinGot
	mu.Unlock()
	if !strings.Contains(raw, "base64 -d | sh") || strings.Contains(raw, `"'Qwen/`) {
		t.Fatalf("bad terminal stdin payload: %q", raw)
	}
	if len(events) < 4 {
		t.Fatalf("expected >=4 progress events from log tail, got %d (%+v)", len(events), events)
	}
}

func startMockColabRuntimeServer(t *testing.T, mu *sync.Mutex, stdinGot *string, polls *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/terminals":
			_, _ = io.WriteString(w, `{"name":"1"}`)
		case strings.HasPrefix(r.URL.Path, "/terminals/websocket/"):
			handleMockWS(w, r, mu, stdinGot)
		case r.URL.Path == "/api/contents/tmp/colabllm.log":
			_, _ = io.WriteString(w, `{"content":"`+mockLogContent(mu, polls)+`"}`)
		case r.URL.Path == "/proxy/8000/v1/models":
			mu.Lock()
			ready := *polls >= 2
			mu.Unlock()
			if !ready {
				http.Error(w, "booting", http.StatusBadGateway)
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"Qwen/Qwen2.5-1.5B-Instruct-GGUF"}]}`)
		case r.URL.Path == "/proxy/8000/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"PONG\"}}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
}

func mockLogContent(mu *sync.Mutex, polls *int) string {
	mu.Lock()
	*polls++
	n := *polls
	mu.Unlock()
	lines := []string{
		`[colabllm:progress] {\"stage\":\"hardware\",\"gpu\":\"Tesla T4\",\"vram_gb\":16.1,\"ram_gb\":53.2,\"disk_gb\":253.0}`,
		`[colabllm:progress] {\"stage\":\"select\",\"file\":\"qwen2.5-1.5b-q4.gguf\",\"total\":1066227232,\"of\":1}`,
	}
	if n >= 2 {
		lines = append(lines,
			`[colabllm:progress] {\"stage\":\"download\",\"file\":\"qwen2.5-1.5b-q4.gguf\",\"done\":1066227232,\"total\":1066227232,\"bps\":120000000,\"idx\":1,\"of\":1}`,
			`[colabllm:progress] {\"stage\":\"load\",\"detail\":\"Loading model weights into GPU...\"}`,
		)
	}
	return strings.Join(lines, `\n`)
}

func handleMockWS(w http.ResponseWriter, r *http.Request, mu *sync.Mutex, stdinGot *string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	h := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(h[:]) + "\r\n\r\n")
	_ = rw.Flush()
	if msg := readMaskedTextFrame(rw.Reader); msg != "" {
		mu.Lock()
		*stdinGot = msg
		mu.Unlock()
	}
}

func readMaskedTextFrame(br *bufio.Reader) string {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return ""
	}
	n := int(hdr[1] & 0x7f)
	if n == 126 {
		var ext uint16
		_ = binary.Read(br, binary.BigEndian, &ext)
		n = int(ext)
	} else if n == 127 {
		var ext uint64
		_ = binary.Read(br, binary.BigEndian, &ext)
		n = int(ext)
	}
	var mask [4]byte
	_, _ = io.ReadFull(br, mask[:])
	payload := make([]byte, n)
	_, _ = io.ReadFull(br, payload)
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return string(bytes.TrimSpace(payload))
}
