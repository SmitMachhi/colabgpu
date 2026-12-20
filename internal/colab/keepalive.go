// keepalive.go maintains a persistent :8080 Jupyter kernel WebSocket sending silent execute_request
// ("pass") and Ping frames so Colab's kernel_manager_proxy sees activity and keeps the VM alive.
// Honest limit: keeps a VM alive only while a local colabgpu process stays attached.
package colab

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const DefaultKeepAliveInterval = 60 * time.Second

type keepAliveResult int

const (
	kaStopped keepAliveResult = iota
	kaRotate
	kaReconnect
)

// StartKeepAlive opens a self-healing persistent :8080 Jupyter kernel WebSocket and sends silent
// execute_request ("pass") plus Ping frames every interval until ctx is canceled or stop is called.
func StartKeepAlive(ctx context.Context, cl *Client, rt Runtime, interval time.Duration) func() {
	if needsPort8080(rt.ConnectionInfo.URL) && (cl == nil || strings.TrimSpace(rt.Name) == "") {
		return func() {}
	}
	if interval <= 0 {
		interval = DefaultKeepAliveInterval
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var hc *http.Client
		if cl != nil && cl.HTTP != nil {
			hc = cl.HTTP
		} else {
			tr := envTransport()
			defer tr.CloseIdleConnections()
			hc = &http.Client{Timeout: 15 * time.Second, Transport: tr}
		}
		runKeepAliveLoop(loopCtx, cl, hc, rt, interval)
	}()
	return sync.OnceFunc(func() { cancel(); <-done })
}

func runKeepAliveLoop(ctx context.Context, cl *Client, hc *http.Client, rt Runtime, interval time.Duration) {
	conn, attempt := rt.ConnectionInfo, 0
	canRefresh, needRefresh := cl != nil && strings.TrimSpace(rt.Name) != "", needsPort8080(rt.ConnectionInfo.URL)
	for ctx.Err() == nil {
		if needRefresh && canRefresh {
			rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			fresh, err := cl.getRuntime(rctx, rt.Name)
			cancel()
			if err != nil || strings.TrimSpace(fresh.ConnectionInfo.URL) == "" {
				if !waitKeepAliveBackoff(ctx, interval, attempt) {
					return
				}
				attempt++
				continue
			}
			conn = fresh.ConnectionInfo
		}
		if needsPort8080(conn.URL) {
			if !waitKeepAliveBackoff(ctx, interval, attempt) {
				return
			}
			attempt++
			continue
		}
		res, healthy := holdKeepAliveSession(ctx, hc, conn, canRefresh, interval)
		if healthy {
			attempt = 0
		}
		switch res {
		case kaStopped:
			return
		case kaRotate:
			needRefresh, attempt = true, 0
		case kaReconnect:
			if ctx.Err() != nil || !waitKeepAliveBackoff(ctx, interval, attempt) {
				return
			}
			needRefresh, attempt = true, attempt+1
		}
	}
}

func holdKeepAliveSession(ctx context.Context, hc *http.Client, conn ConnectionInfo, canRefresh bool, interval time.Duration) (keepAliveResult, bool) {
	dialCtx, cancelDial := context.WithTimeout(ctx, 15*time.Second)
	kernelID, err := createKernel(dialCtx, hc, conn)
	if err != nil {
		cancelDial()
		return kaReconnect, false
	}
	sessionID := newUUID()
	wsPath := "/api/kernels/" + url.PathEscape(kernelID) + "/channels?session_id=" + url.QueryEscape(sessionID)
	ws, err := DialWS(dialCtx, conn, wsPath)
	cancelDial()
	if err != nil {
		deleteKernel(hc, conn, kernelID)
		return kaReconnect, false
	}
	defer deleteKernel(hc, conn, kernelID)
	return pumpKeepAliveWS(ctx, ws, sessionID, conn.ExpireTime, canRefresh, interval)
}

func pumpKeepAliveWS(ctx context.Context, ws *WSConn, sessionID, expireTime string, canRefresh bool, interval time.Duration) (keepAliveResult, bool) {
	ws.SetReadIdle(max(3*interval, 200*time.Millisecond))
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			if _, err := ws.ReadText(); err != nil {
				return
			}
		}
	}()
	defer func() {
		_ = ws.Close()
		<-readDone
	}()
	if err := sendKeepAliveExec(ws, sessionID); err != nil {
		return kaReconnect, false
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var rotCh <-chan time.Time
	if canRefresh {
		rot := time.NewTimer(refreshDelay(expireTime))
		defer rot.Stop()
		rotCh = rot.C
	}
	healthy := false
	for {
		select {
		case <-ctx.Done():
			stopWSGracefully(ws, readDone)
			return kaStopped, healthy
		case <-readDone:
			return kaReconnect, healthy
		case <-rotCh:
			stopWSGracefully(ws, readDone)
			return kaRotate, true
		case <-tick.C:
			if sendKeepAliveExec(ws, sessionID) != nil || ws.WritePing([]byte("keepalive")) != nil {
				return kaReconnect, healthy
			}
			healthy = true
		}
	}
}

func sendKeepAliveExec(ws *WSConn, sessionID string) error {
	msg, err := buildKernelExecuteMsg(sessionID, "pass")
	if err != nil {
		return err
	}
	return ws.WriteText(msg)
}

func needsPort8080(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return true
	}
	h := u.Hostname()
	return stripPortPrefix(h) != h && !strings.HasPrefix(h, "8080-")
}

func waitKeepAliveBackoff(ctx context.Context, interval time.Duration, attempt int) bool {
	base, maxWait := 2*time.Second, 15*time.Second
	if interval < time.Second {
		base, maxWait = max(interval, 10*time.Millisecond), max(interval*4, 50*time.Millisecond)
	}
	t := time.NewTimer(min(base<<min(attempt, 4), maxWait))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func stopWSGracefully(ws *WSConn, readDone <-chan struct{}) {
	_ = ws.WriteClose()
	t := time.NewTimer(50 * time.Millisecond)
	defer t.Stop()
	select {
	case <-readDone:
	case <-t.C:
	}
}
