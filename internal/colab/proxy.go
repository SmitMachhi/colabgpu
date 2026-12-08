// proxy.go runs a strict 127.0.0.1 PQC TLS 1.3 reverse proxy with Bearer auth and token refresh.
package colab

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

type ProxyInfo struct {
	Model           string    `json:"model"`
	RemoteModel     string    `json:"remote_model"`
	GPU             string    `json:"gpu"`
	Shape           string    `json:"shape,omitempty"`
	RuntimeName     string    `json:"runtime_name"`
	LocalURL        string    `json:"local_url"`
	BaseURL         string    `json:"base_url,omitempty"`
	APIKey          string    `json:"api_key,omitempty"`
	CACertPath      string    `json:"ca_cert_path,omitempty"`
	PQCGroup        string    `json:"pqc_group,omitempty"`
	ContextSize     int       `json:"context_size,omitempty"`
	UseSubpathProxy bool      `json:"use_subpath_proxy,omitempty"`
	RemotePort      int       `json:"remote_port,omitempty"`
	LastTPS         float64   `json:"last_tps,omitempty"`
	TPSHistory      []float64 `json:"tps_history,omitempty"`
	Balance         float64   `json:"ccu_balance,omitempty"`
	BurnRate        float64   `json:"ccu_burn_rate,omitempty"`
	StartedAt       time.Time `json:"started_at"`
}

// StartProxy listens on 127.0.0.1 with TLS 1.3 PQC (X25519MLKEM768) + Bearer auth.
func StartProxy(ctx context.Context, client *Client, rt Runtime, info ProxyInfo, stateDir string, port int, idle, ttl time.Duration, cancelAll context.CancelFunc) (ProxyInfo, error) {
	if port < 0 {
		port = 18100
	}
	caPath, caCert, caKey, err := pqc.EnsureLocalCA(stateDir)
	if err != nil {
		return ProxyInfo{}, fmt.Errorf("local PQC CA: %w", err)
	}
	leaf, err := pqc.IssueLoopbackLeaf(caCert, caKey)
	if err != nil {
		return ProxyInfo{}, fmt.Errorf("loopback PQC cert: %w", err)
	}
	apiKey, err := pqc.NewAPIKey()
	if err != nil {
		return ProxyInfo{}, err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return ProxyInfo{}, fmt.Errorf("listen loopback proxy: %w", err)
	}
	info.LocalURL = "https://" + ln.Addr().String()
	info.BaseURL = info.LocalURL + "/v1"
	info.APIKey, info.CACertPath, info.PQCGroup = apiKey, caPath, "X25519MLKEM768 (PQC)"
	saveSession(stateDir, info)

	var connPtr atomic.Pointer[ConnectionInfo]
	connPtr.Store(&rt.ConnectionInfo)
	var lastAct, inFlight atomic.Int64
	lastAct.Store(time.Now().UnixNano())

	mux := buildProxyMux(&connPtr, &lastAct, &inFlight, info, cancelAll)
	srv := &http.Server{Handler: secureMiddleware(apiKey, mux), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(tls.NewListener(ln, pqc.ServerTLSConfig(leaf))) }()
	go refreshLoop(ctx, client, rt.Name, info.RemotePort, info.UseSubpathProxy, &connPtr)
	go watchDeadlines(ctx, srv, stateDir, &lastAct, &inFlight, idle, ttl, cancelAll)
	return info, nil
}

func secureMiddleware(apiKey string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !pqc.IsLoopbackRequest(r) {
			http.Error(w, "loopback Host/Origin required", http.StatusForbidden)
			return
		}
		if !pqc.VerifyRequestAuth(r, apiKey) {
			http.Error(w, "invalid API key", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func buildProxyMux(connPtr *atomic.Pointer[ConnectionInfo], lastAct, inFlight *atomic.Int64, info ProxyInfo, cancelAll context.CancelFunc) http.Handler {
	rp := &httputil.ReverseProxy{
		Transport:     envTransport(),
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			cur := connPtr.Load()
			pURL, err := resolveTargetURL(cur.URL, info.RemotePort, info.UseSubpathProxy)
			if err != nil {
				return
			}
			if target, err := url.Parse(pURL); err == nil {
				pr.SetURL(target)
				pr.Out.Host = target.Host
				pr.Out.Header.Del("Authorization")
				pr.Out.Header.Del("x-api-key")
				pr.Out.Header.Set("X-Colab-Client-Agent", "colab-cli")
				if cur.Token != "" {
					pr.Out.Header.Set("X-Colab-Runtime-Proxy-Token", cur.Token)
				}
			}
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/_colabgpu/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		safe := info
		safe.APIKey = ""
		_ = json.NewEncoder(w).Encode(safe)
	})
	mux.HandleFunc("/_colabgpu/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if cancelAll != nil {
			cancelAll()
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		inFlight.Add(1)
		lastAct.Store(time.Now().UnixNano())
		defer func() {
			lastAct.Store(time.Now().UnixNano())
			inFlight.Add(-1)
		}()
		rp.ServeHTTP(w, r)
	})
	return mux
}

func refreshLoop(ctx context.Context, client *Client, rtName string, rport int, subpath bool, ptr *atomic.Pointer[ConnectionInfo]) {
	if client == nil || rtName == "" {
		return
	}
	if rport <= 0 {
		rport = 8000
	}
	for {
		wait := refreshDelay(ptr.Load().ExpireTime)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		cur := *ptr.Load()
		if !subpath {
			if pc, err := client.FetchPortProxyToken(ctx, Runtime{Name: rtName, ConnectionInfo: cur}, rport); err == nil && pc.Token != "" {
				ptr.Store(&pc)
				continue
			}
		}
		if rt, err := client.getRuntime(ctx, rtName); err == nil && rt.ConnectionInfo.Token != "" {
			ci := rt.ConnectionInfo
			ptr.Store(&ci)
		}
	}
}

func refreshDelay(expireRFC3339 string) time.Duration {
	if t, err := time.Parse(time.RFC3339, expireRFC3339); err == nil {
		if d := time.Until(t) - 5*time.Minute; d > time.Minute {
			return d
		}
	}
	return 45 * time.Minute
}

func watchDeadlines(ctx context.Context, srv *http.Server, stateDir string, lastAct, inFlight *atomic.Int64, idle, ttl time.Duration, cancelAll context.CancelFunc) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			removeSession(stateDir)
			sctx, c := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(sctx)
			c()
			return
		case <-tick.C:
			if ttl > 0 && time.Since(start) >= ttl && cancelAll != nil {
				cancelAll()
			}
			last := time.Unix(0, lastAct.Load())
			if idle > 0 && inFlight.Load() == 0 && time.Since(last) >= idle && cancelAll != nil {
				cancelAll()
			}
		}
	}
}
