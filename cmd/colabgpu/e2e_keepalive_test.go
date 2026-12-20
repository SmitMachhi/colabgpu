package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
)

func upgradeKeepAliveTestWS(w http.ResponseWriter, r *http.Request) (net.Conn, *bufio.ReadWriter, bool) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || r.Header.Get("Sec-WebSocket-Key") == "" {
		return nil, nil, false
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, nil, false
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, nil, false
	}
	h := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, _ = rw.WriteString(
		"HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: websocket\r\n" +
			"Connection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(h[:]) + "\r\n\r\n",
	)
	_ = rw.Flush()
	return conn, rw, true
}

func readMaskedWSFrameFull(br *bufio.Reader) (byte, string, bool) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return 0, "", false
	}
	n := int(hdr[1] & 0x7f)
	if n == 126 {
		var ext uint16
		if err := binary.Read(br, binary.BigEndian, &ext); err != nil {
			return 0, "", false
		}
		n = int(ext)
	} else if n == 127 {
		var ext uint64
		if err := binary.Read(br, binary.BigEndian, &ext); err != nil {
			return 0, "", false
		}
		n = int(ext)
	}
	var mask [4]byte
	if _, err := io.ReadFull(br, mask[:]); err != nil {
		return 0, "", false
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(br, payload); err != nil {
		return 0, "", false
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return hdr[0], string(payload), true
}

func isValidKeepAliveExecMsg(payload string) bool {
	var msg struct {
		Header struct {
			MsgID   string `json:"msg_id"`
			Session string `json:"session"`
			MsgType string `json:"msg_type"`
			Version string `json:"version"`
		} `json:"header"`
		Content struct {
			Code         string `json:"code"`
			Silent       bool   `json:"silent"`
			StoreHistory bool   `json:"store_history"`
		} `json:"content"`
		Channel string `json:"channel"`
	}
	if json.Unmarshal([]byte(payload), &msg) != nil {
		return false
	}
	return msg.Header.MsgType == "execute_request" &&
		msg.Header.Version == "5.3" &&
		msg.Header.MsgID != "" &&
		msg.Header.Session != "" &&
		msg.Content.Code == "pass" &&
		msg.Content.Silent &&
		!msg.Content.StoreHistory &&
		msg.Channel == "shell"
}

func parseKernelChannelsID(path string) (string, bool) {
	if !strings.HasPrefix(path, "/api/kernels/") || !strings.HasSuffix(path, "/channels") {
		return "", false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/kernels/"), "/channels")
	return id, id != "" && !strings.Contains(id, "/")
}

func TestE2EKeepAlivePersistentKernelWS(t *testing.T) {
	var creates, upgrades, execs, pings, deletes atomic.Int32
	var sawServerPong, sawClose, badExecMsg, badPingPayload, badCreateBody atomic.Bool
	var wsWG sync.WaitGroup

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/kernels":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "tok-8080" || r.Header.Get("X-Colab-Client-Agent") != "colab-cli" {
				http.Error(w, "missing headers", http.StatusUnauthorized)
				return
			}
			var body struct {
				Name string `json:"name"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name != "python3" {
				badCreateBody.Store(true)
			}
			creates.Add(1)
			_, _ = io.WriteString(w, `{"id":"k-1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/kernels/k-1/channels":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "tok-8080" {
				http.Error(w, "missing ws token", http.StatusUnauthorized)
				return
			}
			conn, rw, ok := upgradeKeepAliveTestWS(w, r)
			if !ok {
				http.Error(w, "upgrade failed", http.StatusBadRequest)
				return
			}
			upgrades.Add(1)
			wsWG.Add(1)
			defer wsWG.Done()
			defer conn.Close()
			writeServerWSFrame(rw, 0x81, []byte(`{"header":{"msg_type":"status"},"content":{"execution_state":"idle"},"channel":"iopub"}`))
			writeServerWSFrame(rw, 0x89, []byte("srv-hb"))
			_ = rw.Flush()
			for {
				op, payload, ok := readMaskedWSFrameFull(rw.Reader)
				if !ok {
					return
				}
				switch op {
				case 0x81:
					if !isValidKeepAliveExecMsg(payload) {
						badExecMsg.Store(true)
					}
					execs.Add(1)
					writeServerWSFrame(rw, 0x81, []byte(`{"header":{"msg_type":"execute_reply"},"content":{"status":"ok"},"channel":"shell"}`))
					_ = rw.Flush()
				case 0x89:
					if payload != "keepalive" {
						badPingPayload.Store(true)
					}
					pings.Add(1)
					writeServerWSFrame(rw, 0x8A, []byte(payload))
					_ = rw.Flush()
				case 0x8A:
					if payload == "srv-hb" {
						sawServerPong.Store(true)
					}
				case 0x88:
					sawClose.Store(true)
					writeServerWSFrame(rw, 0x88, nil)
					_ = rw.Flush()
					return
				}
			}
		case r.Method == http.MethodDelete && r.URL.Path == "/api/kernels/k-1":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "tok-8080" {
				http.Error(w, "missing delete token", http.StatusUnauthorized)
				return
			}
			deletes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, Token: "oauth-tok", HTTP: srv.Client()}
	rt := colab.Runtime{
		Name:           "projects/p/runtimes/r-ws",
		ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "tok-8080"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := colab.StartKeepAlive(ctx, cl, rt, 25*time.Millisecond)

	deadline := time.Now().Add(3 * time.Second)
	for (execs.Load() < 3 || pings.Load() < 2 || !sawServerPong.Load()) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	stop()
	stop() // idempotent
	wsWG.Wait()

	afterExecs := execs.Load()
	afterPings := pings.Load()
	if creates.Load() != 1 || upgrades.Load() != 1 || badCreateBody.Load() {
		t.Fatalf("expected 1 python3 kernel create + 1 WS upgrade, got creates=%d upgrades=%d badBody=%v",
			creates.Load(), upgrades.Load(), badCreateBody.Load())
	}
	if afterExecs < 3 || badExecMsg.Load() {
		t.Fatalf("expected >= 3 valid execute_request frames, got execs=%d badExec=%v", afterExecs, badExecMsg.Load())
	}
	if afterPings < 2 || badPingPayload.Load() {
		t.Fatalf("expected >= 2 valid keepalive Ping frames, got pings=%d badPayload=%v", afterPings, badPingPayload.Load())
	}
	if !sawServerPong.Load() {
		t.Fatal("reader did not respond to server Ping with Pong")
	}
	if !sawClose.Load() {
		t.Fatal("expected WS Close (0x88) frame on stop()")
	}
	if deletes.Load() != 1 {
		t.Fatalf("expected DELETE /api/kernels/k-1 on stop(), got %d", deletes.Load())
	}
	time.Sleep(80 * time.Millisecond)
	if execs.Load() != afterExecs || pings.Load() != afterPings {
		t.Fatalf("frames continued after stop(): execs %d->%d pings %d->%d", afterExecs, execs.Load(), afterPings, pings.Load())
	}
}

func TestE2EKeepAliveSelfHealingReconnect(t *testing.T) {
	var kernelSeq, refreshes, execsK1, execsK2 atomic.Int32
	var sawCloseK2, sawFreshAuth, sawFreshProxyTok, badExecMsg atomic.Bool
	var mu sync.Mutex
	deleted := map[string]int{}
	var wsWG sync.WaitGroup

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/projects/p/runtimes/r-heal":
			if r.Header.Get("Authorization") == "Bearer oauth-v2" {
				sawFreshAuth.Store(true)
			}
			refreshes.Add(1)
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name:           "projects/p/runtimes/r-heal",
				ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "tok-v2"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/kernels":
			n := kernelSeq.Add(1)
			if n >= 2 && r.Header.Get("X-Colab-Runtime-Proxy-Token") == "tok-v2" {
				sawFreshProxyTok.Store(true)
			}
			_, _ = fmt.Fprintf(w, `{"id":"k-%d"}`, n)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/kernels/"):
			kernelID, ok := parseKernelChannelsID(r.URL.Path)
			if !ok {
				http.NotFound(w, r)
				return
			}
			conn, rw, ok := upgradeKeepAliveTestWS(w, r)
			if !ok {
				http.Error(w, "upgrade failed", http.StatusBadRequest)
				return
			}
			wsWG.Add(1)
			defer wsWG.Done()
			defer conn.Close()
			for {
				op, payload, ok := readMaskedWSFrameFull(rw.Reader)
				if !ok {
					return
				}
				switch op {
				case 0x81:
					if !isValidKeepAliveExecMsg(payload) {
						badExecMsg.Store(true)
					}
					if kernelID == "k-1" {
						execsK1.Add(1)
						// Abruptly drop the first kernel WS to force refresh + reconnect.
						return
					}
					execsK2.Add(1)
					writeServerWSFrame(rw, 0x81, []byte(`{"header":{"msg_type":"execute_reply"},"content":{"status":"ok"},"channel":"shell"}`))
					_ = rw.Flush()
				case 0x89:
					writeServerWSFrame(rw, 0x8A, []byte(payload))
					_ = rw.Flush()
				case 0x88:
					if kernelID == "k-2" {
						sawCloseK2.Store(true)
					}
					writeServerWSFrame(rw, 0x88, nil)
					_ = rw.Flush()
					return
				}
			}
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/kernels/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/kernels/")
			mu.Lock()
			deleted[id]++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{
		BaseURL: srv.URL,
		Token:   "oauth-v1",
		HTTP:    srv.Client(),
		TokenFunc: func(context.Context) (string, error) {
			return "oauth-v2", nil
		},
	}
	rt := colab.Runtime{
		Name:           "projects/p/runtimes/r-heal",
		ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "tok-v1"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := colab.StartKeepAlive(ctx, cl, rt, 25*time.Millisecond)

	deadline := time.Now().Add(5 * time.Second)
	for execsK2.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	stop()
	wsWG.Wait()

	if execsK1.Load() < 1 {
		t.Fatalf("expected initial kernel WS to send >= 1 execute_request, got %d", execsK1.Load())
	}
	if refreshes.Load() < 1 || !sawFreshAuth.Load() || !sawFreshProxyTok.Load() {
		t.Fatalf("expected GET /v1beta/{runtime} refresh with fresh token, got refreshes=%d freshAuth=%v freshProxyTok=%v",
			refreshes.Load(), sawFreshAuth.Load(), sawFreshProxyTok.Load())
	}
	if execsK2.Load() < 3 || badExecMsg.Load() || !sawCloseK2.Load() {
		t.Fatalf("expected reconnected k-2 to resume execute_request and close cleanly, got execs=%d badExec=%v close=%v",
			execsK2.Load(), badExecMsg.Load(), sawCloseK2.Load())
	}
	mu.Lock()
	del1, del2 := deleted["k-1"], deleted["k-2"]
	mu.Unlock()
	if del1 < 1 || del2 < 1 {
		t.Fatalf("expected DELETE for both k-1 and k-2, got k-1=%d k-2=%d", del1, del2)
	}
}

func TestE2EKeepAliveResolvesPort8000To8080(t *testing.T) {
	var mu sync.Mutex
	var events []string
	var execs, pings, deletes atomic.Int32
	var sawClose, badExecMsg atomic.Bool
	wsUpgraded := make(chan string, 4)
	wsDeleted := make(chan string, 4)
	var wsWG sync.WaitGroup

	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/projects/p/runtimes/r-p8000":
			record("getRuntime")
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name: "projects/p/runtimes/r-p8000",
				ConnectionInfo: colab.ConnectionInfo{
					URL:        srv.URL,
					Token:      "tok-8080",
					ExpireTime: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/kernels":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "tok-8080" {
				http.Error(w, "expected resolved 8080 token", http.StatusUnauthorized)
				return
			}
			record("createKernel")
			_, _ = io.WriteString(w, `{"id":"k-8080"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/kernels/k-8080/channels":
			conn, rw, ok := upgradeKeepAliveTestWS(w, r)
			if !ok {
				http.Error(w, "upgrade failed", http.StatusBadRequest)
				return
			}
			record("wsUpgrade")
			select {
			case wsUpgraded <- "k-8080":
			default:
			}
			wsWG.Add(1)
			defer wsWG.Done()
			defer conn.Close()
			for {
				op, payload, ok := readMaskedWSFrameFull(rw.Reader)
				if !ok {
					return
				}
				switch op {
				case 0x81:
					if !isValidKeepAliveExecMsg(payload) {
						badExecMsg.Store(true)
					}
					execs.Add(1)
				case 0x89:
					pings.Add(1)
					writeServerWSFrame(rw, 0x8A, []byte(payload))
					_ = rw.Flush()
				case 0x88:
					sawClose.Store(true)
					writeServerWSFrame(rw, 0x88, nil)
					_ = rw.Flush()
					return
				}
			}
		case r.Method == http.MethodDelete && r.URL.Path == "/api/kernels/k-8080":
			deletes.Add(1)
			select {
			case wsDeleted <- "k-8080":
			default:
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "oauth", HTTP: srv.Client()}
	rtPort8000 := colab.Runtime{
		Name: "projects/p/runtimes/r-p8000",
		ConnectionInfo: colab.ConnectionInfo{
			URL:        "https://8000-gpu-t4-abc.prod.colab.dev",
			Token:      "tok-8000",
			ExpireTime: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
	}

	// 1. Direct StartKeepAlive with a port-8000 URL must resolve :8080 via GET /v1beta/{runtime} first.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := colab.StartKeepAlive(ctx, cl, rtPort8000, 25*time.Millisecond)

	deadline := time.Now().Add(3 * time.Second)
	for (execs.Load() < 2 || pings.Load() < 1) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	stop()
	wsWG.Wait()

	mu.Lock()
	gotEvents := append([]string(nil), events...)
	mu.Unlock()
	if len(gotEvents) < 3 || gotEvents[0] != "getRuntime" || gotEvents[1] != "createKernel" || gotEvents[2] != "wsUpgrade" {
		t.Fatalf("expected [getRuntime createKernel wsUpgrade ...], got %v", gotEvents)
	}
	if execs.Load() < 2 || badExecMsg.Load() || pings.Load() < 1 || !sawClose.Load() || deletes.Load() < 1 {
		t.Fatalf("expected >= 2 execs + >= 1 ping + close + delete after resolving 8080, got execs=%d badExec=%v pings=%d close=%v deletes=%d",
			execs.Load(), badExecMsg.Load(), pings.Load(), sawClose.Load(), deletes.Load())
	}

	// 2. StartProxy wiring with a port-8000 ConnectionInfo must also resolve :8080 and open kernel WS.
	// Drain channels from sub-check 1.
	for len(wsUpgraded) > 0 {
		<-wsUpgraded
	}
	for len(wsDeleted) > 0 {
		<-wsDeleted
	}
	pctx, pcancel := context.WithCancel(context.Background())
	_, err := colab.StartProxy(pctx, cl, rtPort8000, colab.ProxyInfo{
		Model: "org/m", GPU: "T4", RuntimeName: rtPort8000.Name, RemotePort: 8000, StartedAt: time.Now(),
	}, t.TempDir(), 0, time.Minute, time.Minute, pcancel)
	if err != nil {
		t.Fatalf("StartProxy: %v", err)
	}
	select {
	case <-wsUpgraded:
	case <-time.After(3 * time.Second):
		pcancel()
		t.Fatal("StartProxy did not resolve :8080 and upgrade keepalive kernel WS")
	}
	pcancel()
	select {
	case <-wsDeleted:
	case <-time.After(3 * time.Second):
		t.Fatal("StartProxy did not clean up keepalive kernel on shutdown")
	}
	wsWG.Wait()
}

func TestE2EPinnedRuntimeMissingDoesNotProvisionFallback(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)
	jPath := filepath.Join(cfgDir, "journal.json")

	otherT4 := colab.Runtime{
		Name:           "projects/p/runtimes/other-t4",
		RuntimeSpec:    colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "T4", Shape: "SHAPE_STANDARD"},
		ConnectionInfo: colab.ConnectionInfo{URL: "https://8080-gpu-t4-other-c.prod.r.colab.dev", Token: "t4"},
	}
	liveG4 := colab.Runtime{
		Name:           "projects/p/runtimes/live-g4",
		RuntimeSpec:    colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "G4", Shape: "SHAPE_HIGHMEM"},
		ConnectionInfo: colab.ConnectionInfo{URL: "https://8080-gpu-g4-live-c.prod.r.colab.dev", Token: "g4"},
	}
	saveExecSession(cfgDir, execSession{RuntimeName: otherT4.Name, GPU: "T4", AgentToken: "tok-t4", CreatedAt: time.Now()})
	saveExecSession(cfgDir, execSession{RuntimeName: liveG4.Name, GPU: "G4", AgentToken: "tok-g4", CreatedAt: time.Now().Add(-time.Minute)})

	// 1. matchWarmComputePaths must NOT fall back to other active runtimes when wantName is missing.
	if rt, _, reused := matchWarmComputePaths([]colab.Runtime{otherT4}, "projects/p/runtimes/dead-g4", "auto", false, cfgDir, jPath); reused || rt.Name != "" {
		t.Fatalf("pinned missing runtime fell back to %q (reused=%v)", rt.Name, reused)
	}

	// 2. acquireComputeWithClient must return an error and NEVER call POST /v1beta/runtimes.
	var created atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1beta/runtimes") {
			created.Add(1)
			http.Error(w, "must not allocate fallback runtime", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "tok", HTTP: srv.Client()}
	stEmpty := colab.AccountStatus{
		Tier:         "PRO_PLUS",
		EligibleGPUs: []string{"G4", "T4"},
		Specs: []colab.UnlockedSpec{
			{Variant: "VARIANT_GPU", Accelerator: "G4", Shapes: []string{"SHAPE_STANDARD"}},
			{Variant: "VARIANT_GPU", Accelerator: "T4", Shapes: []string{"SHAPE_STANDARD"}},
		},
	}
	var errBuf bytes.Buffer
	_, err := acquireComputeWithClient(context.Background(), cl, stEmpty, computeOpts{
		gpuMode: "auto", runtimeName: "projects/p/runtimes/dead-g4", label: "exec",
	}, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "projects/p/runtimes/dead-g4") || !strings.Contains(err.Error(), "not active") {
		t.Fatalf("expected missing pinned runtime error, got %v", err)
	}
	if created.Load() != 0 {
		t.Fatalf("silently provisioned %d runtime(s) for dead --runtime", created.Load())
	}

	// 3. Even when another T4 runtime is active, dead --runtime must error and not attach or provision.
	stOther := stEmpty
	stOther.ActiveRuntimes = []colab.Runtime{otherT4}
	_, err = acquireComputeWithClient(context.Background(), cl, stOther, computeOpts{
		gpuMode: "auto", runtimeName: "projects/p/runtimes/dead-g4", label: "exec",
	}, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "projects/p/runtimes/dead-g4") {
		t.Fatalf("expected error with other active runtime present, got %v", err)
	}
	if created.Load() != 0 {
		t.Fatalf("silently provisioned %d runtime(s) when other T4 active", created.Load())
	}

	// 4. Combining --runtime and --new must fail explicitly.
	_, err = acquireComputeWithClient(context.Background(), cl, stOther, computeOpts{
		gpuMode: "auto", runtimeName: otherT4.Name, forceNew: true, label: "exec",
	}, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "--runtime") {
		t.Fatalf("expected --runtime + --new conflict error, got %v", err)
	}

	// 5. Pinned live runtime must reuse that exact runtime without provisioning.
	stLive := stEmpty
	stLive.ActiveRuntimes = []colab.Runtime{otherT4, liveG4}
	cr, err := acquireComputeWithClient(context.Background(), cl, stLive, computeOpts{
		gpuMode: "auto", runtimeName: liveG4.Name, label: "exec",
	}, &errBuf)
	if err != nil || !cr.reused || cr.rt.Name != liveG4.Name || cr.gpu != "G4" || created.Load() != 0 {
		t.Fatalf("expected exact reuse of live-g4, got cr=%+v err=%v created=%d", cr, err, created.Load())
	}
}
