// proxy.go runs a strict 127.0.0.1 reverse proxy with atomic token refresh, health attach, and TTL/idle teardown.
package colab

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// State names every lifecycle phase explicitly (no implicit state machines).
type State int

const (
	StateIdle State = iota
	StateBooting
	StateReady
	StateDraining
	StateStopped
)

// Transition enforces legal forward lifecycle state transitions.
func Transition(from, to State) (State, error) {
	switch {
	case from == StateIdle && to == StateBooting,
		from == StateBooting && (to == StateReady || to == StateDraining || to == StateStopped),
		from == StateReady && (to == StateDraining || to == StateStopped),
		from == StateDraining && to == StateStopped:
		return to, nil
	default:
		return from, fmt.Errorf("illegal transition %d -> %d", from, to)
	}
}

type ProxyInfo struct {
	Model           string    `json:"model"`
	RemoteModel     string    `json:"remote_model"`
	GPU             string    `json:"gpu"`
	RuntimeName     string    `json:"runtime_name"`
	LocalURL        string    `json:"local_url"`
	UseSubpathProxy bool      `json:"use_subpath_proxy,omitempty"`
	StartedAt       time.Time `json:"started_at"`
}

// StartProxy listens strictly on 127.0.0.1, refreshes ~1hr Colab tokens, and stops on cancel/TTL/idle.
func StartProxy(ctx context.Context, client *Client, rt Runtime, info ProxyInfo, port int, idle, ttl time.Duration, cancelAll context.CancelFunc) (string, error) {
	if port < 0 {
		port = 18100
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return "", fmt.Errorf("listen loopback proxy: %w", err)
	}
	addr := ln.Addr().String()
	info.LocalURL = "http://" + addr

	var connPtr atomic.Pointer[ConnectionInfo]
	connPtr.Store(&rt.ConnectionInfo)
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())

	mux := buildProxyMux(&connPtr, &lastActivity, info, cancelAll)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	go refreshLoop(ctx, client, rt.Name, &connPtr)
	go watchDeadlines(ctx, srv, &lastActivity, idle, ttl, cancelAll)
	return addr, nil
}

func buildProxyMux(connPtr *atomic.Pointer[ConnectionInfo], lastAct *atomic.Int64, info ProxyInfo, cancelAll context.CancelFunc) http.Handler {
	rp := &httputil.ReverseProxy{
		Transport:     envTransport(),
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			lastAct.Store(time.Now().UnixNano())
			cur := connPtr.Load()
			var pURL string
			var err error
			if info.UseSubpathProxy {
				pURL = strings.TrimRight(strings.TrimSpace(cur.URL), "/") + "/proxy/8000"
			} else {
				pURL, err = PortProxyURL(cur.URL, 8000)
			}
			if err != nil {
				return
			}
			if target, err := url.Parse(pURL); err == nil {
				pr.SetURL(target)
				pr.Out.Host = target.Host
				if cur.Token != "" {
					pr.Out.Header.Set("X-Colab-Runtime-Proxy-Token", cur.Token)
				}
			}
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/_colabllm/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(info)
	})
	mux.HandleFunc("/_colabllm/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if cancelAll != nil {
			cancelAll()
		}
	})
	mux.Handle("/", rp)
	return mux
}

func refreshLoop(ctx context.Context, client *Client, rtName string, ptr *atomic.Pointer[ConnectionInfo]) {
	if client == nil || rtName == "" {
		return
	}
	for {
		wait := refreshDelay(ptr.Load().ExpireTime)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if rt, err := client.GetRuntime(ctx, rtName); err == nil && rt.ConnectionInfo.Token != "" {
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

func watchDeadlines(ctx context.Context, srv *http.Server, lastAct *atomic.Int64, idle, ttl time.Duration, cancelAll context.CancelFunc) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			sctx, c := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(sctx)
			c()
			return
		case <-tick.C:
			if ttl > 0 && time.Since(start) >= ttl && cancelAll != nil {
				cancelAll()
			}
			last := time.Unix(0, lastAct.Load())
			if idle > 0 && time.Since(last) >= idle && cancelAll != nil {
				cancelAll()
			}
		}
	}
}

// ProbeLocalProxy checks if a running colabllm proxy is listening on 127.0.0.1:port.
func ProbeLocalProxy(ctx context.Context, port int) (ProxyInfo, bool) {
	if port <= 0 {
		return ProxyInfo{}, false
	}
	c := &http.Client{Timeout: 500 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/_colabllm/health", port), nil)
	if err != nil {
		return ProxyInfo{}, false
	}
	resp, err := c.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return ProxyInfo{}, false
	}
	defer resp.Body.Close()
	var info ProxyInfo
	if json.NewDecoder(resp.Body).Decode(&info) != nil || info.LocalURL == "" {
		return ProxyInfo{}, false
	}
	return info, true
}
