package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

func reserveFreeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve local port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// Bug A: StartProxy with empty stateDir must not crash on EnsureLocalCA and must not clobber session.json.
func TestE2EBugAStartProxyEmptyStateDirAndConcurrentCA(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("APPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	t.Setenv("HOME", cfgRoot)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "pqc-ok:"+r.URL.Path)
	}))
	defer backend.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := colab.Runtime{Name: "projects/p/runtimes/r1", ConnectionInfo: colab.ConnectionInfo{URL: backend.URL, Token: "rt"}}
	info, err := colab.StartProxy(ctx, nil, rt, colab.ProxyInfo{
		Model: "port:8000", GPU: "G4", RuntimeName: rt.Name, UseSubpathProxy: true, RemotePort: 8000, StartedAt: time.Now(),
	}, "", 0, time.Minute, time.Minute, cancel)
	if err != nil {
		t.Fatalf("StartProxy with empty stateDir crashed: %v", err)
	}
	if _, ok := colab.LoadSession(auth.DefaultDir()); ok {
		t.Fatal("StartProxy with empty stateDir must not write session.json")
	}
	hc := pqc.ClientHTTP("127.0.0.1", info.CACertPath, 3*time.Second)
	resp := doAuthReq(t, hc, http.MethodGet, info.LocalURL+"/v1/models", info.APIKey, "")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(raw) != "pqc-ok:/proxy/8000/v1/models" {
		t.Fatalf("unexpected PQC proxy response: %q", string(raw))
	}

	// Concurrent StartProxy calls sharing a fresh stateDir must not collide on CA generation.
	sharedDir := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, pcancel := context.WithCancel(context.Background())
			defer pcancel()
			_, perr := colab.StartProxy(pctx, nil, rt, colab.ProxyInfo{
				Model: "port:8000", GPU: "G4", RuntimeName: rt.Name, UseSubpathProxy: true, RemotePort: 8000, StartedAt: time.Now(),
			}, sharedDir, 0, time.Minute, time.Minute, pcancel)
			if perr != nil {
				errs <- perr
			}
		}()
	}
	wg.Wait()
	close(errs)
	for perr := range errs {
		t.Fatalf("concurrent StartProxy CA collision: %v", perr)
	}
}

// Bug A: Plain HTTP loopback multi-port forwarding (e.g. vLLM 8000 + FastAPI 8001), token refresh,
// loopback CSRF guard, pure port-forward CLI parsing, and busy local port error handling.
func TestE2EBugAPlainHTTPMultiPortForwardAndTokenRefresh(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("APPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	t.Setenv("HOME", cfgRoot)

	var vllmTokVersion atomic.Int32
	vllmTokVersion.Store(1)
	var tokenFetches atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/projects/p/runtimes/r-g4":
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name:           "projects/p/runtimes/r-g4",
				ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "rt-8080"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/tun/m/runtime-proxy-token":
			port := r.URL.Query().Get("port")
			if port == "8001" {
				// Force subpath fallback on port 8001 to test both port-token and subpath forwarding.
				http.Error(w, "subpath only", http.StatusNotFound)
				return
			}
			n := tokenFetches.Add(1)
			tok := fmt.Sprintf("tok-8000-v%d", n)
			_, _ = fmt.Fprintf(w, ")]}'\n{\"token\":%q,\"url\":%q,\"tokenExpiresInSeconds\":3600}", tok, srv.URL)
		case r.URL.Path == "/v1/models":
			want := fmt.Sprintf("tok-8000-v%d", vllmTokVersion.Load())
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != want {
				http.Error(w, "expired proxy token", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"vllm-g4-model"}]}`)
		case r.URL.Path == "/proxy/8001/health":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "rt-base-tok" {
				http.Error(w, "bad base token", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"status":"fastapi-ok"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "oauth-tok", HTTP: srv.Client()}
	rt := colab.Runtime{
		Name:           "projects/p/runtimes/r-g4",
		RuntimeSpec:    colab.RuntimeSpecKey{Accelerator: "G4", Shape: "SHAPE_HIGHMEM"},
		ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "rt-base-tok"},
	}

	local8000 := reserveFreeLocalPort(t)
	local8001 := reserveFreeLocalPort(t)
	var logBuf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	infos, cancelFwd, err := startForwardProxies(ctx, cl, rt, []portMapping{
		{Local: local8000, Remote: 8000},
		{Local: local8001, Remote: 8001},
	}, &logBuf)
	if err != nil {
		t.Fatalf("startForwardProxies: %v", err)
	}
	defer cancelFwd()
	if len(infos) != 2 || infos[0].LocalURL != fmt.Sprintf("http://127.0.0.1:%d", local8000) || infos[1].LocalURL != fmt.Sprintf("http://127.0.0.1:%d", local8001) {
		t.Fatalf("unexpected forward infos: %+v", infos)
	}
	if _, ok := colab.LoadSession(auth.DefaultDir()); ok {
		t.Fatal("port forwarder must not write session.json")
	}

	// Plain HTTP curl-equivalent requests must succeed directly with no TLS/CA/Bearer required.
	plainHTTP := &http.Client{Timeout: 3 * time.Second}
	r1, err := plainHTTP.Get(infos[0].LocalURL + "/v1/models")
	if err != nil || r1.StatusCode != http.StatusOK {
		t.Fatalf("plain HTTP GET 8000 failed: resp=%v err=%v", respStatus(r1), err)
	}
	b1, _ := io.ReadAll(r1.Body)
	r1.Body.Close()
	if !strings.Contains(string(b1), "vllm-g4-model") {
		t.Fatalf("unexpected 8000 body: %q", string(b1))
	}

	r2, err := plainHTTP.Get(infos[1].LocalURL + "/health")
	if err != nil || r2.StatusCode != http.StatusOK {
		t.Fatalf("plain HTTP GET 8001 failed: resp=%v err=%v", respStatus(r2), err)
	}
	b2, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if !strings.Contains(string(b2), "fastapi-ok") {
		t.Fatalf("unexpected 8001 body: %q", string(b2))
	}

	// Cross-origin browser CSRF must still be blocked with 403.
	evilReq, _ := http.NewRequest(http.MethodGet, infos[0].LocalURL+"/v1/models", nil)
	evilReq.Header.Set("Origin", "https://evil.example")
	if evilResp, err := plainHTTP.Do(evilReq); err != nil || evilResp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil Origin must return 403, got status=%v err=%v", respStatus(evilResp), err)
	}

	// Simulate Colab rotating/expiring the port-8000 proxy token: 401 must trigger self-healing refresh.
	vllmTokVersion.Store(2)
	if rExpired, err := plainHTTP.Get(infos[0].LocalURL + "/v1/models"); err == nil {
		rExpired.Body.Close()
	}
	deadline := time.Now().Add(3 * time.Second)
	recovered := false
	for time.Now().Before(deadline) {
		if rNext, err := plainHTTP.Get(infos[0].LocalURL + "/v1/models"); err == nil {
			code := rNext.StatusCode
			rNext.Body.Close()
			if code == http.StatusOK {
				recovered = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !recovered || tokenFetches.Load() < 2 {
		t.Fatalf("port forwarder did not self-heal on proxy token rotation (recovered=%v fetches=%d)", recovered, tokenFetches.Load())
	}

	// Busy local port must fail clearly with actionable hint instead of silently picking random port.
	if _, _, err := startForwardProxies(ctx, cl, rt, []portMapping{{Local: local8000, Remote: 8000}}, &logBuf); err == nil || !strings.Contains(err.Error(), "LOCAL:8000") {
		t.Fatalf("expected busy port error with LOCAL:8000 hint, got %v", err)
	}

	// Verify multi-port and pure port-forward CLI parsing (no remote command required).
	cli := buildCLI(t)
	out, code := cli.run("", "exec", "--runtime", "projects/p/runtimes/r1", "--keep", "--port", "8000", "--port", "8001", "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"port":8000`) || !strings.Contains(out, `"ports":["8000","8001"]`) {
		t.Fatalf("pure multi-port exec dry-run failed (%d): %s", code, out)
	}
	out, code = cli.run("", "exec", "--port", "18000:8000,18001:8001", "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"ports":["18000:8000","18001:8001"]`) {
		t.Fatalf("comma+mapped port exec dry-run failed (%d): %s", code, out)
	}
	if dupOut, dupCode := cli.run("", "exec", "--port", "8000", "--port", "8000:8001", "--dry-run"); dupCode == 0 || !strings.Contains(dupOut, "duplicate local") {
		t.Fatalf("expected duplicate local port error, got (%d): %s", dupCode, dupOut)
	}
	if shOut, shCode := cli.run("", "shell", "--port", "8000,8001", "--dry-run", "--json"); shCode != 0 || !strings.Contains(shOut, `"ports":["8000","8001"]`) {
		t.Fatalf("multi-port shell dry-run failed (%d): %s", shCode, shOut)
	}
}

// Bug B: Long-running ExecAgent.Run must survive mid-stream TCP drop + idle blackhole by refreshing
// OAuth & proxy tokens and reattaching via GET /attach?id=...&after=<seq> without duplicating output.
func TestE2EBugBExecAgentStreamDropAutoReattachAndTokenRefresh(t *testing.T) {
	var attachCalls, tokenRefreshes atomic.Int32
	var sawFreshOAuth atomic.Bool
	var stallRelease = make(chan struct{})
	defer close(stallRelease)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/projects/p/runtimes/r-g4":
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name:           "projects/p/runtimes/r-g4",
				ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "rt-8080"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/tun/m/runtime-proxy-token":
			if r.Header.Get("Authorization") == "Bearer oauth-fresh" {
				sawFreshOAuth.Store(true)
			}
			n := tokenRefreshes.Add(1)
			_, _ = fmt.Fprintf(w, ")]}'\n{\"token\":\"proxy-v%d\",\"url\":%q,\"tokenExpiresInSeconds\":3600}", n, srv.URL)
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			_, _ = io.WriteString(w, `{"ok":true,"uv":true,"cwd":"/content/work"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/exec":
			// Emit seq 1 then abruptly close the raw TCP socket (simulating 2h GFE/NAT drop).
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/x-ndjson\r\nConnection: close\r\n\r\n")
			_, _ = rw.WriteString("{\"seq\":1,\"stream\":\"stdout\",\"data\":\"line1\\n\"}\n")
			_ = rw.Flush()
			_ = conn.Close()
		case r.Method == http.MethodGet && r.URL.Path == "/attach":
			if r.URL.Query().Get("id") != "job-long" || r.URL.Query().Get("after") != "1" {
				http.Error(w, "bad attach query "+r.URL.RawQuery, http.StatusBadRequest)
				return
			}
			n := attachCalls.Add(1)
			if n == 1 {
				// First reattach verifies refreshed token proxy-v2 and simulates a silent TCP blackhole.
				if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "proxy-v2" {
					http.Error(w, "expected refreshed proxy-v2", http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/x-ndjson")
				w.WriteHeader(http.StatusOK)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				select {
				case <-stallRelease:
				case <-r.Context().Done():
				}
				return
			}
			// Second reattach completes cleanly with seq 2 and exit 0.
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = io.WriteString(w, "{\"seq\":2,\"stream\":\"stdout\",\"data\":\"line2\\n\"}\n{\"exit\":0}\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{
		BaseURL: srv.URL, TunnelURL: srv.URL, Token: "oauth-initial", HTTP: srv.Client(),
		TokenFunc: func(context.Context) (string, error) { return "oauth-fresh", nil },
	}
	rt := colab.Runtime{Name: "projects/p/runtimes/r-g4", ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "rt-8080"}}
	ag, _, err := colab.ProbeExecAgent(context.Background(), cl, rt, 8123, "agent-secret")
	if err != nil {
		t.Fatalf("ProbeExecAgent: %v", err)
	}
	ag.StreamIdleTimeout = 150 * time.Millisecond

	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rc, err := ag.Run(ctx, colab.ExecRequest{ID: "job-long", Cmd: "while true; do sleep 1; done"}, &stdout, &stderr, nil)
	if err != nil || rc != 0 {
		t.Fatalf("ag.Run after stream drop + idle stall = (rc=%d, err=%v)", rc, err)
	}
	if stdout.String() != "line1\nline2\n" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "line1\nline2\n")
	}
	if attachCalls.Load() < 2 || tokenRefreshes.Load() < 2 || !sawFreshOAuth.Load() {
		t.Fatalf("expected >=2 attaches, >=2 proxy token refreshes, and fresh OAuth; got attaches=%d refreshes=%d freshOAuth=%v",
			attachCalls.Load(), tokenRefreshes.Load(), sawFreshOAuth.Load())
	}
}

// Bug B: Verify real embedded Python exec_agent.py keeps a running job alive across abrupt HTTP
// disconnect and resumes from cursor via GET /attach without duplicating output.
func TestE2EBugBRealPythonExecAgentDetachedReattach(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	port := reserveFreeLocalPort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	workDir := t.TempDir()
	cmd := exec.CommandContext(ctx, py, "-u", filepath.Join("..", "..", "internal", "colab", "exec_agent.py"), strconv.Itoa(port))
	cmd.Env = append(os.Environ(), "COLABGPU_AGENT_TOKEN=py-test-tok", "COLABGPU_WORKDIR="+workDir)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start exec_agent.py: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	hc := &http.Client{Timeout: 5 * time.Second}
	ready := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
		req.Header.Set("X-Colabgpu-Token", "py-test-tok")
		if resp, rerr := hc.Do(req); rerr == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		t.Fatal("exec_agent.py did not become ready")
	}

	// Start a job that prints part1, sleeps briefly, prints part2, and exits 0.
	body, _ := json.Marshal(colab.ExecRequest{
		ID: "py-reattach-1", CWD: workDir,
		Cmd: "echo part1; sleep 0.35; echo part2",
	})
	req1, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/exec", bytes.NewReader(body))
	req1.Header.Set("X-Colabgpu-Token", "py-test-tok")
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := (&http.Client{}).Do(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("POST /exec failed: resp=%v err=%v", respStatus(resp1), err)
	}
	sc1 := bufio.NewScanner(resp1.Body)
	if !sc1.Scan() {
		t.Fatalf("expected first NDJSON event, err=%v", sc1.Err())
	}
	var firstEv struct {
		Seq  int64  `json:"seq"`
		Data string `json:"data"`
	}
	if err := json.Unmarshal(sc1.Bytes(), &firstEv); err != nil || firstEv.Seq < 1 || !strings.Contains(firstEv.Data, "part1") {
		t.Fatalf("unexpected first event %q: %v", sc1.Text(), err)
	}
	// Abruptly close the initial HTTP connection while the remote command is still sleeping.
	_ = resp1.Body.Close()

	// Reattach using cursor after=firstEv.Seq; must receive part2 + exit 0 without replaying part1.
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/attach?id=py-reattach-1&after=%d", baseURL, firstEv.Seq), nil)
	req2.Header.Set("X-Colabgpu-Token", "py-test-tok")
	resp2, err := (&http.Client{}).Do(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("GET /attach failed: resp=%v err=%v", respStatus(resp2), err)
	}
	defer resp2.Body.Close()
	raw2, _ := io.ReadAll(resp2.Body)
	txt2 := string(raw2)
	if strings.Contains(txt2, "part1") || !strings.Contains(txt2, "part2") || !strings.Contains(txt2, `"exit": 0`) {
		t.Fatalf("unexpected /attach stream: %s", txt2)
	}
}

// Bug B: KeepAlive must detect silently blackholed WebSockets via read idle timeout,
// proactively rotate tokens before ExpireTime, and WSConn.StartPingLoop must keep idle WS alive.
func TestE2EBugBKeepAliveBlackholeReadTimeoutAndProactiveRotation(t *testing.T) {
	// 1. Half-open/blackholed WS socket on k-1 (server never replies) must trigger reconnect to k-2.
	var kernelSeq, execsK2, refreshes atomic.Int32
	var wsWG sync.WaitGroup
	releaseBlackhole := make(chan struct{})
	defer close(releaseBlackhole)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/projects/p/runtimes/r-bh":
			refreshes.Add(1)
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name:           "projects/p/runtimes/r-bh",
				ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "tok-v2"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/kernels":
			n := kernelSeq.Add(1)
			_, _ = fmt.Fprintf(w, `{"id":"k-%d"}`, n)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/kernels/"):
			kid, ok := parseKernelChannelsID(r.URL.Path)
			if !ok {
				http.NotFound(w, r)
				return
			}
			conn, rw, ok := upgradeKeepAliveTestWS(w, r)
			if !ok {
				return
			}
			wsWG.Add(1)
			defer wsWG.Done()
			defer conn.Close()
			if kid == "k-1" {
				// Simulate a silently blackholed socket: accept bytes, send ZERO replies or Pongs.
				go func() {
					_, _ = io.Copy(io.Discard, rw.Reader)
				}()
				<-releaseBlackhole
				return
			}
			for {
				op, payload, ok := readMaskedWSFrameFull(rw.Reader)
				if !ok {
					return
				}
				switch op {
				case 0x81:
					execsK2.Add(1)
					writeServerWSFrame(rw, 0x81, []byte(`{"header":{"msg_type":"execute_reply"},"content":{"status":"ok"},"channel":"shell"}`))
					_ = rw.Flush()
				case 0x89:
					writeServerWSFrame(rw, 0x8A, []byte(payload))
					_ = rw.Flush()
				case 0x88:
					writeServerWSFrame(rw, 0x88, nil)
					_ = rw.Flush()
					return
				}
			}
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/kernels/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, Token: "oauth", HTTP: srv.Client()}
	rt := colab.Runtime{Name: "projects/p/runtimes/r-bh", ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "tok-v1"}}
	stop := colab.StartKeepAlive(context.Background(), cl, rt, 40*time.Millisecond)
	deadline := time.Now().Add(4 * time.Second)
	for execsK2.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	if execsK2.Load() < 2 || refreshes.Load() < 1 {
		t.Fatalf("blackholed WS did not trigger read-timeout reconnect: execsK2=%d refreshes=%d", execsK2.Load(), refreshes.Load())
	}

	// 2. Proactive token rotation before ExpireTime must rotate cleanly without waiting for error.
	var rotSeq, rotRefreshes atomic.Int32
	var sawRotatedToken atomic.Bool
	var rotSrv *httptest.Server
	rotSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/projects/p/runtimes/r-rot":
			rotRefreshes.Add(1)
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name: "projects/p/runtimes/r-rot",
				ConnectionInfo: colab.ConnectionInfo{
					URL:        rotSrv.URL,
					Token:      "tok-rotated",
					ExpireTime: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/kernels":
			if r.Header.Get("X-Colab-Runtime-Proxy-Token") == "tok-rotated" {
				sawRotatedToken.Store(true)
			}
			_, _ = fmt.Fprintf(w, `{"id":"kr-%d"}`, rotSeq.Add(1))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/kernels/"):
			conn, rw, ok := upgradeKeepAliveTestWS(w, r)
			if !ok {
				return
			}
			defer conn.Close()
			for {
				op, payload, ok := readMaskedWSFrameFull(rw.Reader)
				if !ok {
					return
				}
				if op == 0x89 {
					writeServerWSFrame(rw, 0x8A, []byte(payload))
					_ = rw.Flush()
				} else if op == 0x88 {
					writeServerWSFrame(rw, 0x88, nil)
					_ = rw.Flush()
					return
				}
			}
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer rotSrv.Close()

	rotCl := &colab.Client{BaseURL: rotSrv.URL, Token: "oauth", HTTP: rotSrv.Client()}
	rotRT := colab.Runtime{
		Name: "projects/p/runtimes/r-rot",
		ConnectionInfo: colab.ConnectionInfo{
			URL:        rotSrv.URL,
			Token:      "tok-expiring",
			ExpireTime: time.Now().Add(120 * time.Millisecond).UTC().Format(time.RFC3339Nano),
		},
	}
	stopRot := colab.StartKeepAlive(context.Background(), rotCl, rotRT, 25*time.Millisecond)
	for deadline := time.Now().Add(3 * time.Second); !sawRotatedToken.Load() && time.Now().Before(deadline); {
		time.Sleep(15 * time.Millisecond)
	}
	stopRot()
	if !sawRotatedToken.Load() || rotRefreshes.Load() < 1 {
		t.Fatalf("keepalive did not proactively rotate token before ExpireTime (rotated=%v refreshes=%d)", sawRotatedToken.Load(), rotRefreshes.Load())
	}

	// 3. WSConn.StartPingLoop must send periodic Ping frames on idle terminal WebSockets.
	var termPings atomic.Int32
	pingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, ok := upgradeKeepAliveTestWS(w, r)
		if !ok {
			return
		}
		defer conn.Close()
		for {
			op, payload, ok := readMaskedWSFrameFull(rw.Reader)
			if !ok {
				return
			}
			if op == 0x89 {
				termPings.Add(1)
				writeServerWSFrame(rw, 0x8A, []byte(payload))
				_ = rw.Flush()
			} else if op == 0x88 {
				return
			}
		}
	}))
	defer pingSrv.Close()

	ws, err := colab.DialTerminalWS(context.Background(), colab.ConnectionInfo{URL: pingSrv.URL, Token: "t"}, "pty-idle")
	if err != nil {
		t.Fatalf("DialTerminalWS: %v", err)
	}
	done := make(chan struct{})
	go ws.StartPingLoop(done, 20*time.Millisecond)
	for deadline := time.Now().Add(2 * time.Second); termPings.Load() < 3 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	close(done)
	_ = ws.Close()
	if termPings.Load() < 3 {
		t.Fatalf("expected >=3 WebSocket pings from StartPingLoop, got %d", termPings.Load())
	}
}

// Bug C: Ensure stale/missing runtimes, --no-alloc, pure --port, PID-owned live runtimes,
// explicit GPU mismatch, and dead --runtime NEVER silently allocate a fallback T4.
func TestE2EBugCNoAccidentalT4Allocation(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("APPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)
	t.Setenv("HOME", cfgRoot)

	var created atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1beta/runtimes") {
			created.Add(1)
			http.Error(w, "must not allocate T4 fallback", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "tok", HTTP: srv.Client()}
	stEmpty := colab.AccountStatus{
		Tier: "PRO_PLUS", EligibleGPUs: []string{"G4", "T4"},
		Specs: []colab.UnlockedSpec{
			{Variant: "VARIANT_GPU", Accelerator: "G4", Shapes: []string{"SHAPE_HIGHMEM", "SHAPE_STANDARD"}},
			{Variant: "VARIANT_GPU", Accelerator: "T4", Shapes: []string{"SHAPE_STANDARD"}},
		},
	}
	liveG4 := colab.Runtime{
		Name: "projects/p/runtimes/live-g4", RuntimeSpec: colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "G4", Shape: "SHAPE_HIGHMEM"},
		ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "g4"},
	}
	liveT4 := colab.Runtime{
		Name: "projects/p/runtimes/live-t4", RuntimeSpec: colab.RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: "T4", Shape: "SHAPE_STANDARD"},
		ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "t4"},
	}

	var errBuf bytes.Buffer
	ctx := context.Background()

	// 1. --no-alloc with no active runtimes must fail fast and never allocate.
	if _, err := acquireComputeWithClient(ctx, cl, stEmpty, computeOpts{gpuMode: "auto", noAlloc: true}, &errBuf); err == nil || !strings.Contains(err.Error(), "no active") {
		t.Fatalf("--no-alloc expected error, got %v", err)
	}
	// 2. --no-alloc + --new conflict must fail fast.
	if _, err := acquireComputeWithClient(ctx, cl, stEmpty, computeOpts{gpuMode: "auto", noAlloc: true, forceNew: true}, &errBuf); err == nil || !strings.Contains(err.Error(), "--no-alloc") {
		t.Fatalf("--no-alloc + --new expected conflict error, got %v", err)
	}
	// 3. Pure port-forward (shareActive + noAlloc) when G4 dropped must fail fast without allocating T4.
	if _, err := acquireComputeWithClient(ctx, cl, stEmpty, computeOpts{gpuMode: "auto", noAlloc: true, shareActive: true}, &errBuf); err == nil {
		t.Fatal("pure port-forward with no active runtime must fail")
	}
	// 4. --runtime <live-t4> combined with explicit -g G4 must fail fast instead of attaching wrong GPU.
	stWithT4 := stEmpty
	stWithT4.ActiveRuntimes = []colab.Runtime{liveT4}
	if _, err := acquireComputeWithClient(ctx, cl, stWithT4, computeOpts{gpuMode: "G4", runtimeName: liveT4.Name, gpuExplicit: true}, &errBuf); err == nil || !strings.Contains(err.Error(), "not RTX PRO 6000") {
		t.Fatalf("mismatched --runtime + -g G4 expected error, got %v", err)
	}

	// 5. Stale exec_sessions.json (previous G4 dropped) + plain `colabgpu exec -- cmd` (no -g, no --new)
	// MUST NOT silently fall back to allocating a T4!
	saveExecSession(auth.DefaultDir(), execSession{RuntimeName: "projects/p/runtimes/dropped-g4", GPU: "G4", AgentToken: "old", CreatedAt: time.Now()})
	if _, err := acquireComputeWithClient(ctx, cl, stEmpty, computeOpts{gpuMode: "auto"}, &errBuf); err == nil || !strings.Contains(err.Error(), "dropped-g4") || !strings.Contains(err.Error(), "no longer active") {
		t.Fatalf("stale G4 session must block silent T4 fallback, got %v", err)
	}

	// 6. Live G4 owned by another live PID (e.g. detached keepalive process):
	//    (a) plain `colabgpu exec -- cmd` must NOT silently allocate a T4!
	//    (b) pure port-forward (`shareActive: true, noAlloc: true`) attaches cleanly without overwriting/detaching the owner's lease!
	clearExecSessions(auth.DefaultDir())
	jPath := colab.DefaultJournalPath()
	otherPID := os.Getppid()
	_ = colab.RecordLease(jPath, colab.Lease{RuntimeName: liveG4.Name, GPU: "G4", PID: otherPID, CreatedAt: time.Now()})
	stWithG4 := stEmpty
	stWithG4.ActiveRuntimes = []colab.Runtime{liveG4}
	if _, err := acquireComputeWithClient(ctx, cl, stWithG4, computeOpts{gpuMode: "auto"}, &errBuf); err == nil || !strings.Contains(err.Error(), "in use by PID") {
		t.Fatalf("PID-owned live G4 must block silent T4 fallback, got %v", err)
	}
	cr, err := acquireComputeWithClient(ctx, cl, stWithG4, computeOpts{gpuMode: "auto", noAlloc: true, shareActive: true}, &errBuf)
	if err != nil || !cr.reused || cr.rt.Name != liveG4.Name {
		t.Fatalf("pure port-forward must attach to live G4, got cr=%+v err=%v", cr, err)
	}
	cr.detachFn()
	if ownerAfter := colab.ActiveLeasePID(jPath, liveG4.Name); ownerAfter != otherPID {
		t.Fatalf("shared port-forward detach clobbered live owner PID: got %d, want %d", ownerAfter, otherPID)
	}

	// 7. Explicit -g G4 when G4 is busy must only try G4, never T4.
	attempts, candidates, err := buildAttempts("G4", stEmpty, 1)
	if err != nil || len(candidates) != 1 || candidates[0] != "G4" || len(attempts) == 0 {
		t.Fatalf("explicit -g G4 attempts = (%+v, %v, %v), must only target G4", attempts, candidates, err)
	}
	for _, a := range attempts {
		if a.gpu != "G4" {
			t.Fatalf("explicit -g G4 included fallback GPU %q", a.gpu)
		}
	}

	if created.Load() != 0 {
		t.Fatalf("unexpected POST /v1beta/runtimes allocations: %d (want 0)", created.Load())
	}
}

// Review fixes: concurrent ag.Refresh + ag.Run reattach (-race), initial POST /exec error
// preservation on /attach 404, Python agent invalid-cwd/FD-reuse/kill safety, and CLI flag checks.
func TestE2EExecAgentConcurrentRefreshReattachRace(t *testing.T) {
	var rtVer, attachCalls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/projects/p/runtimes/r-race":
			n := rtVer.Add(1)
			_ = json.NewEncoder(w).Encode(colab.Runtime{
				Name:           "projects/p/runtimes/r-race",
				ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: fmt.Sprintf("rt-tok-%d", n)},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/proxy/8123/exec":
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/x-ndjson\r\nConnection: close\r\n\r\n")
			_, _ = rw.WriteString("{\"seq\":1,\"stream\":\"stdout\",\"data\":\"a\"}\n")
			_ = rw.Flush()
			_ = conn.Close()
		case r.Method == http.MethodGet && r.URL.Path == "/proxy/8123/attach":
			if attachCalls.Add(1) <= 2 {
				http.Error(w, "transient gateway error", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = io.WriteString(w, "{\"seq\":2,\"stream\":\"stdout\",\"data\":\"b\"}\n{\"exit\":0}\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "oauth", HTTP: srv.Client()}
	rt := colab.Runtime{Name: "projects/p/runtimes/r-race", ConnectionInfo: colab.ConnectionInfo{URL: srv.URL, Token: "rt-tok-0"}}
	ag := &colab.ExecAgent{
		BaseURL: srv.URL + "/proxy/8123", Token: "tok", ProxyToken: "rt-tok-0",
		UseSubpath: true, Port: 8123, HTTP: srv.Client(), Client: cl, Runtime: rt,
		StreamIdleTimeout: 100 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stopRefresh := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopRefresh:
					return
				default:
					ag.Refresh(ctx, cl, rt, 8123)
				}
			}
		}()
	}

	var stdout bytes.Buffer
	rc, err := ag.Run(ctx, colab.ExecRequest{ID: "race-job", Cmd: "echo ab"}, &stdout, io.Discard, nil)
	close(stopRefresh)
	wg.Wait()
	if err != nil || rc != 0 || stdout.String() != "ab" {
		t.Fatalf("concurrent Refresh+Run = (rc=%d, out=%q, err=%v), want (0, ab, nil)", rc, stdout.String(), err)
	}
	if rtVer.Load() < 2 {
		t.Fatalf("expected concurrent Runtime refreshes, got %d", rtVer.Load())
	}
}

func TestE2EExecAgentPreservesPostErrorOnAttach404AndCLIFlags(t *testing.T) {
	// 1. Initial POST /exec fails before reaching agent (502) -> /attach returns 404 -> preserve 502!
	var postStatus atomic.Int32
	postStatus.Store(http.StatusBadGateway)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/exec":
			if postStatus.Load() == http.StatusOK {
				hj, _ := w.(http.Hijacker)
				conn, rw, err := hj.Hijack()
				if err != nil {
					return
				}
				_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/x-ndjson\r\nConnection: close\r\n\r\n")
				_ = rw.Flush()
				_ = conn.Close()
				return
			}
			http.Error(w, "upstream proxy down", http.StatusBadGateway)
		case r.Method == http.MethodGet && r.URL.Path == "/attach":
			http.Error(w, `{"error":"job not found"}`, http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ag := &colab.ExecAgent{BaseURL: srv.URL, Token: "tok", HTTP: srv.Client(), StreamIdleTimeout: 100 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := ag.Run(ctx, colab.ExecRequest{ID: "never-started", Cmd: "echo hi"}, io.Discard, io.Discard, nil); err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), "upstream proxy down") {
		t.Fatalf("expected preserved POST 502 error, got %v", err)
	}
	// If POST /exec did receive 200 OK before dropping, /attach 404 is returned.
	postStatus.Store(http.StatusOK)
	if _, err := ag.Run(ctx, colab.ExecRequest{ID: "vanished", Cmd: "echo hi"}, io.Discard, io.Discard, nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected 404 after started stream vanished, got %v", err)
	}

	// 2. CLI polish: empty --port after valid --port must fail; fleet mode must reject --no-alloc.
	cli := buildCLI(t)
	if out, code := cli.run("", "exec", "--port", "8000", "--port", "", "--dry-run"); code == 0 || !strings.Contains(out, "invalid --port") {
		t.Fatalf("expected error for --port 8000 --port \"\", got (%d): %s", code, out)
	}
	if out, code := cli.run("", "exec", "-n", "2", "--no-alloc", "--dry-run", "--", "echo", "hi"); code == 0 || !strings.Contains(out, "--no-alloc") {
		t.Fatalf("expected error for fleet --no-alloc, got (%d): %s", code, out)
	}
}

func TestE2EPythonExecAgentWorkerErrorAndFDReuse(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	port := reserveFreeLocalPort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	workDir := t.TempDir()
	blockerFile := filepath.Join(workDir, "not-a-dir")
	if err := os.WriteFile(blockerFile, []byte("x"), 0600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}

	cmd := exec.CommandContext(ctx, py, "-u", filepath.Join("..", "..", "internal", "colab", "exec_agent.py"), strconv.Itoa(port))
	cmd.Env = append(os.Environ(), "COLABGPU_AGENT_TOKEN=py-err-tok", "COLABGPU_WORKDIR="+workDir)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start exec_agent.py: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	hc := &http.Client{Timeout: 5 * time.Second}
	ready := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
		req.Header.Set("X-Colabgpu-Token", "py-err-tok")
		if resp, rerr := hc.Do(req); rerr == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		t.Fatal("exec_agent.py did not become ready")
	}

	ag := &colab.ExecAgent{BaseURL: baseURL, Token: "py-err-tok", HTTP: hc, StreamIdleTimeout: 3 * time.Second}

	// 1. Invalid CWD (a regular file) must NOT hang _stream_job; must return exit 1 + stderr error.
	var errOut bytes.Buffer
	rc, err := ag.Run(ctx, colab.ExecRequest{ID: "bad-cwd", CWD: blockerFile, Cmd: "echo nope"}, io.Discard, &errOut, nil)
	if err != nil || rc != 1 || !strings.Contains(errOut.String(), "exec error") {
		t.Fatalf("bad cwd job = (rc=%d, stderr=%q, err=%v), want (1, exec error, nil)", rc, errOut.String(), err)
	}

	// 2. Run multiple sequential jobs to exercise pipe close + FD reuse without EBADF corruption.
	for i := 0; i < 6; i++ {
		var out bytes.Buffer
		rc, err := ag.Run(ctx, colab.ExecRequest{ID: fmt.Sprintf("fd-job-%d", i), CWD: workDir, Cmd: fmt.Sprintf("echo ok-%d", i)}, &out, io.Discard, nil)
		if err != nil || rc != 0 || strings.TrimSpace(out.String()) != fmt.Sprintf("ok-%d", i) {
			t.Fatalf("job %d failed: rc=%d out=%q err=%v", i, rc, out.String(), err)
		}
	}

	// 3. Killing an already-finished job returns 404 cleanly without crashing the agent.
	if err := ag.Kill(ctx, "fd-job-0", "INT"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("kill finished job = %v, want HTTP 404", err)
	}
	if h, err := ag.Health(ctx); err != nil || !h.OK {
		t.Fatalf("agent /health after jobs/kill failed: (%+v, %v)", h, err)
	}
}
