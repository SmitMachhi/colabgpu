// exec_idle.go provides idle-read stream watchdogs and reconnect helpers for ExecAgent.
package colab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type streamResult struct {
	rc      int
	done    bool
	started bool
	sawData bool
	err     error
}

type execHTTPError struct {
	status int
	body   string
}

func (e *execHTTPError) Error() string {
	return fmt.Sprintf("remote exec HTTP %d: %s", e.status, e.body)
}

func isAuthExecErr(err error) bool {
	var he *execHTTPError
	return errors.As(err, &he) && (he.status == http.StatusUnauthorized || he.status == http.StatusForbidden)
}

func isPermanentExecErr(err error) bool {
	var he *execHTTPError
	return errors.As(err, &he) && he.status >= 400 && he.status < 500 && !isAuthExecErr(err)
}

func isAttachNotFound(err error) bool {
	var he *execHTTPError
	return errors.As(err, &he) && he.status == http.StatusNotFound
}

func (a *ExecAgent) runtimeGone(ctx context.Context) bool {
	rtName := strings.TrimSpace(a.runtimeSnapshot().Name)
	if a.Client == nil || rtName == "" {
		return false
	}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, err := a.Client.getRuntime(qctx, rtName)
	cancel()
	return err != nil && strings.Contains(err.Error(), "HTTP 404")
}

func (a *ExecAgent) streamIdle() time.Duration {
	if a.StreamIdleTimeout > 0 {
		return a.StreamIdleTimeout
	}
	return defaultExecStreamIdle
}

func waitAttachBackoff(ctx context.Context, idle time.Duration, attempt int) bool {
	base, maxW := time.Second, 15*time.Second
	if idle < time.Second {
		base, maxW = 20*time.Millisecond, 100*time.Millisecond
	}
	t := time.NewTimer(min(base<<min(attempt, 4), maxW))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

type idleReadCloser struct {
	rc       io.ReadCloser
	timeout  time.Duration
	mu       sync.Mutex
	timer    *time.Timer
	timedOut atomic.Bool
}

func newIdleReadCloser(rc io.ReadCloser, timeout time.Duration) *idleReadCloser {
	w := &idleReadCloser{rc: rc, timeout: timeout}
	if timeout > 0 {
		w.timer = time.AfterFunc(timeout, func() {
			w.timedOut.Store(true)
			_ = rc.Close()
		})
	}
	return w
}

func (w *idleReadCloser) Read(p []byte) (int, error) {
	n, err := w.rc.Read(p)
	w.mu.Lock()
	if w.timer != nil {
		if err == nil {
			w.timer.Reset(w.timeout)
		} else {
			w.timer.Stop()
		}
	}
	w.mu.Unlock()
	if err != nil && w.timedOut.Load() {
		return n, errors.New("remote exec stream idle timeout")
	}
	return n, err
}

func (w *idleReadCloser) Close() error {
	w.mu.Lock()
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
	return w.rc.Close()
}

func clientOrDefault(cl *Client) *http.Client {
	if cl != nil && cl.HTTP != nil {
		return cl.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: envTransport()}
}

func fetchOptionalPortConn(ctx context.Context, cl *Client, rt Runtime, port int) (ConnectionInfo, error) {
	if cl == nil || cl.Token == "" {
		return ConnectionInfo{}, errors.New("no client token")
	}
	return cl.FetchPortProxyToken(ctx, rt, port)
}
