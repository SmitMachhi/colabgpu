// forward.go runs plain HTTP loopback port-forwarders and shared proxy token refresh loops.
// Honest limits: local leg is unencrypted loopback-only HTTP (127.0.0.1 + Host/Origin guard);
// upstream leg to Colab uses TLS 1.3 PQC with automatic proxy token refresh.
package colab

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

type ForwardInfo struct {
	LocalURL   string `json:"local_url"`
	LocalPort  int    `json:"local_port"`
	RemotePort int    `json:"remote_port"`
	Subpath    bool   `json:"use_subpath_proxy,omitempty"`
}

// StartForwardProxy binds 127.0.0.1:<localPort> (plain HTTP) and forwards to remotePort on rt.
// Does not touch session.json or CA files so multiple ports and processes never collide.
func StartForwardProxy(ctx context.Context, client *Client, rt Runtime, localPort, remotePort int) (ForwardInfo, error) {
	if remotePort < 1 || remotePort > 65535 {
		return ForwardInfo{}, fmt.Errorf("invalid remote port %d (must be 1..65535)", remotePort)
	}
	if localPort < 0 || localPort > 65535 {
		return ForwardInfo{}, fmt.Errorf("invalid local port %d (must be 0..65535)", localPort)
	}
	conn, subpath := resolveInitialPortConn(ctx, client, rt, remotePort)
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
	if err != nil {
		if localPort > 0 {
			return ForwardInfo{}, fmt.Errorf("listen 127.0.0.1:%d: %w (use --port LOCAL:%d to pick another local port)", localPort, err, remotePort)
		}
		return ForwardInfo{}, fmt.Errorf("listen loopback forwarder: %w", err)
	}
	boundPort := ln.Addr().(*net.TCPAddr).Port
	var connPtr atomic.Pointer[proxyConn]
	pc := proxyConn{ConnectionInfo: conn, UseSubpath: subpath}
	connPtr.Store(&pc)
	refreshCh := make(chan struct{}, 1)
	rp := newProxyHandler(&connPtr, remotePort, false, refreshCh)
	srv := &http.Server{Handler: loopbackOnlyMiddleware(rp), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	go refreshLoop(ctx, client, rt.Name, remotePort, subpath, &connPtr, refreshCh, false)
	go shutdownServerOnCancel(ctx, srv)
	return ForwardInfo{
		LocalURL:   fmt.Sprintf("http://127.0.0.1:%d", boundPort),
		LocalPort:  boundPort,
		RemotePort: remotePort,
		Subpath:    subpath,
	}, nil
}

func resolveInitialPortConn(ctx context.Context, client *Client, rt Runtime, remotePort int) (ConnectionInfo, bool) {
	if client != nil {
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		pc, err := client.FetchPortProxyToken(tctx, rt, remotePort)
		cancel()
		if err == nil && pc.URL != "" {
			return pc, false
		}
	}
	return rt.ConnectionInfo, true
}

func loopbackOnlyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !pqc.IsLoopbackRequest(r) {
			http.Error(w, "loopback Host/Origin required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func shutdownServerOnCancel(ctx context.Context, srv *http.Server) {
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srv.Shutdown(sctx)
	cancel()
}

func signalRefresh(ch chan<- struct{}) {
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func refreshLoop(ctx context.Context, client *Client, rtName string, rport int, subpath bool, ptr *atomic.Pointer[proxyConn], triggerCh <-chan struct{}, withKeepAlive bool) {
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
	if withKeepAlive {
		defer StartKeepAlive(ctx, client, Runtime{Name: rtName, ConnectionInfo: old.ConnectionInfo}, 0)()
	}
	var lastReactive time.Time
	failAttempt := 0
	for old != nil && ctx.Err() == nil {
		delay := refreshDelay(old.ExpireTime)
		if failAttempt > 0 {
			delay = min(5*time.Second<<min(failAttempt-1, 3), 30*time.Second)
		}
		if !waitRefreshTrigger(ctx, delay, triggerCh, &lastReactive) {
			return
		}
		if next, ok := refreshProxyConn(ctx, client, rtName, rport, subpath, old); ok {
			ptr.CompareAndSwap(old, &next)
			failAttempt = 0
		} else {
			failAttempt++
		}
		old = ptr.Load()
	}
}

func waitRefreshTrigger(ctx context.Context, delay time.Duration, triggerCh <-chan struct{}, lastReactive *time.Time) bool {
	t := time.NewTimer(delay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		case <-triggerCh:
			if time.Since(*lastReactive) >= 2*time.Second {
				*lastReactive = time.Now()
				return true
			}
		}
	}
}

func refreshProxyConn(ctx context.Context, client *Client, rtName string, rport int, subpath bool, old *proxyConn) (proxyConn, bool) {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !subpath {
		if pc, err := client.FetchPortProxyToken(rctx, Runtime{Name: rtName, ConnectionInfo: old.ConnectionInfo}, rport); err == nil && pc.Token != "" {
			return proxyConn{ConnectionInfo: pc, UseSubpath: false}, true
		}
		if rt, err := client.getRuntime(rctx, rtName); err == nil && rt.ConnectionInfo.URL != "" {
			if pc, err := client.FetchPortProxyToken(rctx, rt, rport); err == nil && pc.Token != "" {
				return proxyConn{ConnectionInfo: pc, UseSubpath: false}, true
			}
		}
		return proxyConn{}, false
	}
	if rt, err := client.getRuntime(rctx, rtName); err == nil && rt.ConnectionInfo.Token != "" {
		return proxyConn{ConnectionInfo: rt.ConnectionInfo, UseSubpath: true}, true
	}
	return proxyConn{}, false
}

func refreshDelay(expireRFC3339 string) time.Duration {
	t, err := time.Parse(time.RFC3339Nano, expireRFC3339)
	if err != nil {
		return 45 * time.Minute
	}
	rem := time.Until(t)
	switch {
	case rem <= 0:
		return 15 * time.Second
	case rem > 6*time.Minute:
		return rem - 5*time.Minute
	case rem > 2*time.Minute:
		return time.Minute
	default:
		return max(rem/2, 25*time.Millisecond)
	}
}
