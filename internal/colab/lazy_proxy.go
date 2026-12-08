// lazy_proxy.go keeps a fixed PQC HTTPS loopback listener sleeping at 0 CU until first prompt.
package colab

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

type WakeTarget struct {
	Info   ProxyInfo
	Conn   ConnectionInfo
	Client *Client
}

type LazyConfig struct {
	StateDir     string
	Port         int
	DefaultModel string
	Idle         time.Duration
	IdleTick     time.Duration
	Wake         func(context.Context, string) (WakeTarget, error)
	Sleep        func(WakeTarget)
	OnStatus     func(string)
}

type lazyPhase int

const (
	phaseSleeping lazyPhase = iota
	phaseWarm
	phaseClosed
)

type proxyConn struct {
	ConnectionInfo
	UseSubpath bool
}

type lazyState struct {
	mu         sync.Mutex
	rootCtx    context.Context
	cfg        LazyConfig
	cancelAll  context.CancelFunc
	baseInfo   ProxyInfo
	phase      lazyPhase
	inFlight   int
	target     WakeTarget
	wakeCancel context.CancelFunc
	connPtr    atomic.Pointer[proxyConn]
	lastAct    atomic.Int64
}

// StartLazyProxy starts an always-on loopback PQC HTTPS proxy that wakes a Colab GPU on demand.
func StartLazyProxy(ctx context.Context, cfg LazyConfig, cancelAll context.CancelFunc) (ProxyInfo, error) {
	if cfg.Port < 0 {
		cfg.Port = 18100
	}
	caPath, caCert, caKey, err := pqc.EnsureLocalCA(cfg.StateDir)
	if err != nil {
		return ProxyInfo{}, err
	}
	leaf, err := pqc.IssueLoopbackLeaf(caCert, caKey)
	if err != nil {
		return ProxyInfo{}, err
	}
	apiKey, err := pqc.NewAPIKey()
	if err != nil {
		return ProxyInfo{}, err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Port)))
	if err != nil {
		return ProxyInfo{}, err
	}
	baseURL := "https://" + ln.Addr().String()
	info := ProxyInfo{
		Model: cfg.DefaultModel, RemoteModel: cfg.DefaultModel, GPU: "lazy (sleeping)",
		LocalURL: baseURL, BaseURL: baseURL + "/v1", APIKey: apiKey,
		CACertPath: caPath, PQCGroup: "X25519MLKEM768 (PQC)", StartedAt: time.Now(),
	}
	saveSession(cfg.StateDir, info)
	ls := &lazyState{rootCtx: ctx, cfg: cfg, cancelAll: cancelAll, baseInfo: info}
	ls.lastAct.Store(time.Now().UnixNano())
	srv := &http.Server{Handler: secureMiddleware(apiKey, ls.buildMux()), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(tls.NewListener(ln, pqc.ServerTLSConfig(leaf))) }()
	go ls.reapLoop(ctx, srv)
	return info, nil
}

func (s *lazyState) buildMux() http.Handler {
	rp := &httputil.ReverseProxy{
		Transport:     envTransport(),
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			if !isWarmupReq(pr.In) {
				s.lastAct.Store(time.Now().UnixNano())
			}
			cur := s.connPtr.Load()
			if cur == nil {
				return
			}
			pURL, err := resolveTargetURL(cur.URL, 8000, cur.UseSubpath)
			if err != nil {
				return
			}
			if target, err := url.Parse(pURL); err == nil {
				pr.SetURL(target)
				pr.Out.Host = target.Host
				pr.Out.Header.Del("Authorization")
				pr.Out.Header.Del("x-api-key")
				pr.Out.Header.Del(InternalWarmupHeader)
				pr.Out.Header.Set("X-Colab-Client-Agent", "colab-cli")
				if cur.Token != "" {
					pr.Out.Header.Set("X-Colab-Runtime-Proxy-Token", cur.Token)
				}
			}
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/_colabgpu/health", s.handleHealth)
	mux.HandleFunc("/_colabgpu/stop", s.handleStop)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.handleProxy(rp, w, r) })
	return mux
}

func (s *lazyState) handleHealth(w http.ResponseWriter, _ *http.Request) {
	info := s.baseInfo
	if s.mu.TryLock() {
		if s.phase == phaseWarm {
			info = s.target.Info
		}
		s.mu.Unlock()
	}
	info.APIKey = ""
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(info)
}

func (s *lazyState) handleStop(w http.ResponseWriter, _ *http.Request) {
	if s.cancelAll != nil {
		s.cancelAll()
	}
	s.mu.Lock()
	s.phase = phaseClosed
	s.sleepLocked()
	s.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}
