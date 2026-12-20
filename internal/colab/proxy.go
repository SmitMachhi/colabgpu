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
	var connPtr atomic.Pointer[proxyConn]
	pc := proxyConn{ConnectionInfo: rt.ConnectionInfo, UseSubpath: info.UseSubpathProxy}
	connPtr.Store(&pc)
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

func newProxyHandler(connPtr *atomic.Pointer[proxyConn], remotePort int) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport: envTransport(), FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			cur := connPtr.Load()
			if cur == nil {
				return
			}
			pURL, err := resolveTargetURL(cur.URL, remotePort, cur.UseSubpath)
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
}

func buildProxyMux(connPtr *atomic.Pointer[proxyConn], lastAct, inFlight *atomic.Int64, info ProxyInfo, cancelAll context.CancelFunc) http.Handler {
	rp := newProxyHandler(connPtr, info.RemotePort)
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
		if inFlight.Add(1) <= 0 {
			inFlight.Add(-1)
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		warmup := isWarmupReq(r)
		if !warmup {
			lastAct.Store(time.Now().UnixNano())
		}
		defer func() {
			if !warmup {
				lastAct.Store(time.Now().UnixNano())
			}
			inFlight.Add(-1)
		}()
		rp.ServeHTTP(w, r)
	})
	return mux
}

func refreshLoop(ctx context.Context, client *Client, rtName string, rport int, subpath bool, ptr *atomic.Pointer[proxyConn]) {
	if client == nil || rtName == "" {
		return
	}
	if rport <= 0 {
		rport = 8000
	}
	old := ptr.Load()
	if old == nil {
		return
	}
	defer StartKeepAlive(ctx, client, Runtime{Name: rtName, ConnectionInfo: old.ConnectionInfo}, 0)()
	for ; old != nil; old = ptr.Load() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(refreshDelay(old.ExpireTime)):
		}
		if !subpath {
			if pc, err := client.FetchPortProxyToken(ctx, Runtime{Name: rtName, ConnectionInfo: old.ConnectionInfo}, rport); err == nil && pc.Token != "" {
				next := proxyConn{ConnectionInfo: pc, UseSubpath: old.UseSubpath}
				ptr.CompareAndSwap(old, &next)
				continue
			}
		}
		if rt, err := client.getRuntime(ctx, rtName); err == nil && rt.ConnectionInfo.Token != "" {
			next := proxyConn{ConnectionInfo: rt.ConnectionInfo, UseSubpath: old.UseSubpath}
			ptr.CompareAndSwap(old, &next)
		}
	}
}

func refreshDelay(expireRFC3339 string) time.Duration {
	if t, err := time.Parse(time.RFC3339, expireRFC3339); err == nil {
		if d := time.Until(t) - 5*time.Minute; d > time.Minute {
			return d
		}
		return time.Minute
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
			if idle > 0 && time.Since(last) >= idle && inFlight.CompareAndSwap(0, -1<<40) && cancelAll != nil {
				cancelAll()
			}
		}
	}
}
