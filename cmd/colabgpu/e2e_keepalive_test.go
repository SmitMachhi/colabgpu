package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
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

func TestE2EKeepAliveRequestAndHeaders(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"gpu-g4-abc123","port":8080}`))
	jwt8080 := "hdr." + claims + ".sig"

	if got := colab.ExtractEndpoint(colab.ConnectionInfo{URL: "https://8123-gpu-g4-port8123-c.prod.r.colab.dev"}); got != "gpu-g4-port8123" {
		t.Fatalf("ExtractEndpoint(8123) = %q, want gpu-g4-port8123", got)
	}
	if got := colab.ExtractEndpoint(colab.ConnectionInfo{URL: "https://6006-gpu-l4-tb1-c.prod.r.colab.dev"}); got != "gpu-l4-tb1" {
		t.Fatalf("ExtractEndpoint(6006) = %q, want gpu-l4-tb1", got)
	}

	var status atomic.Int32
	status.Store(http.StatusOK)
	var mu sync.Mutex
	var gotMethod, gotPath, gotAuth, gotTunnel, gotAgent, gotProj string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotMethod, gotPath = r.Method, r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotTunnel = r.Header.Get("X-Colab-Tunnel")
		gotAgent = r.Header.Get("X-Colab-Client-Agent")
		gotProj = r.Header.Get("x-goog-user-project")
		mu.Unlock()
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()

	cl := &colab.Client{TunnelURL: srv.URL, Token: "oauth-tok", QuotaProject: "my-proj", HTTP: srv.Client()}
	rt := colab.Runtime{
		Name:           "projects/p/runtimes/r-g4",
		ConnectionInfo: colab.ConnectionInfo{URL: "https://8080-gpu-g4-abc123-c.prod.r.colab.dev", Token: jwt8080},
	}
	if err := cl.KeepAlive(context.Background(), rt); err != nil {
		t.Fatalf("KeepAlive failed: %v", err)
	}
	mu.Lock()
	if gotMethod != http.MethodGet || gotPath != "/tun/m/gpu-g4-abc123/keep-alive/" {
		t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer oauth-tok" || gotTunnel != "Google" || gotAgent != "colab-cli" || gotProj != "" {
		t.Fatalf("unexpected headers: auth=%q tunnel=%q agent=%q proj=%q", gotAuth, gotTunnel, gotAgent, gotProj)
	}
	mu.Unlock()

	status.Store(http.StatusNotFound)
	if err := cl.KeepAlive(context.Background(), rt); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected 404 error from KeepAlive, got %v", err)
	}
	if err := (&colab.Client{}).KeepAlive(context.Background(), rt); err == nil {
		t.Fatal("expected error for missing auth token")
	}
	if err := cl.KeepAlive(context.Background(), colab.Runtime{Name: "projects/p/runtimes/empty"}); err == nil {
		t.Fatal("expected error for missing endpoint")
	}
}

func TestE2EKeepAliveHeartbeatLoopAndTimeoutResilience(t *testing.T) {
	var hits atomic.Int32
	var tokVer atomic.Int32
	tokVer.Store(1)
	var mu sync.Mutex
	var auths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tun/m/gpu-g4-hb1/keep-alive/" || r.Header.Get("X-Colab-Tunnel") != "Google" {
			http.Error(w, "bad keep-alive", http.StatusBadRequest)
			return
		}
		n := hits.Add(1)
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		if n == 1 {
			// Simulate Colab TFE ReadTimeout on first ping; loop must continue ticking.
			select {
			case <-time.After(150 * time.Millisecond):
			case <-r.Context().Done():
			}
			return
		}
		if n == 2 {
			tokVer.Store(2)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	hc := srv.Client()
	hc.Timeout = 40 * time.Millisecond
	cl := &colab.Client{
		TunnelURL: srv.URL,
		Token:     "tok-v1",
		HTTP:      hc,
		TokenFunc: func(context.Context) (string, error) {
			if tokVer.Load() >= 2 {
				return "tok-v2", nil
			}
			return "tok-v1", nil
		},
	}
	rt := colab.Runtime{
		Name:           "projects/p/runtimes/r-hb",
		ConnectionInfo: colab.ConnectionInfo{URL: "https://8080-gpu-g4-hb1-c.prod.r.colab.dev"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := colab.StartKeepAlive(ctx, cl, rt, 25*time.Millisecond)

	deadline := time.Now().Add(2 * time.Second)
	for hits.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	stop()
	stop() // idempotent

	afterStop := hits.Load()
	if afterStop < 3 {
		t.Fatalf("expected >= 3 keep-alive pings across timeout+ticks, got %d", afterStop)
	}
	time.Sleep(80 * time.Millisecond)
	if hits.Load() != afterStop {
		t.Fatalf("keep-alive continued after stop: before=%d after=%d", afterStop, hits.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	sawV1, sawV2 := false, false
	for _, a := range auths {
		if a == "Bearer tok-v1" {
			sawV1 = true
		}
		if a == "Bearer tok-v2" {
			sawV2 = true
		}
	}
	if !sawV1 || !sawV2 {
		t.Fatalf("expected refreshed bearer tokens v1 and v2, got %v", auths)
	}
}

func TestE2EProxyRefreshLoopSendsKeepAlive(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"gpu-g4-proxy1","port":8000}`))
	jwt := "h." + claims + ".s"

	pingCh := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/keep-alive/") {
			pingCh <- r.URL.Path + "|" + r.Header.Get("X-Colab-Tunnel")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cl := &colab.Client{BaseURL: srv.URL, TunnelURL: srv.URL, Token: "oauth", HTTP: srv.Client()}
	rt := colab.Runtime{
		Name: "projects/p/runtimes/r-proxy",
		ConnectionInfo: colab.ConnectionInfo{
			URL: srv.URL, Token: jwt, ExpireTime: time.Now().Add(time.Hour).Format(time.RFC3339),
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := colab.StartProxy(ctx, cl, rt, colab.ProxyInfo{
		Model: "org/m", GPU: "G4", RuntimeName: rt.Name, RemotePort: 8000, StartedAt: time.Now(),
	}, t.TempDir(), 0, time.Minute, time.Minute, cancel)
	if err != nil {
		t.Fatalf("StartProxy: %v", err)
	}

	select {
	case got := <-pingCh:
		if got != "/tun/m/gpu-g4-proxy1/keep-alive/|Google" {
			t.Fatalf("unexpected proxy keep-alive ping: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StartProxy did not send keep-alive ping")
	}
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
