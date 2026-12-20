// keepalive.go sends periodic Colab Tunnel Frontend keep-alive pings to prevent ~20m idle pruning.
// Honest limits: keeps a runtime alive only while a local colabgpu process holds it open; once
// `exec --keep` exits with no local process attached, Colab's backend idle timer resumes.
package colab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultKeepAliveInterval = 60 * time.Second
	keepAlivePingTimeout     = 10 * time.Second
)

// KeepAlive pings Colab's Tunnel Frontend /tun/m/{endpoint}/keep-alive/ to refresh LastActiveTime.
func (c *Client) KeepAlive(ctx context.Context, rt Runtime) error {
	if c == nil || (c.Token == "" && c.TokenFunc == nil) {
		return fmt.Errorf("missing colab auth token")
	}
	ep := ExtractEndpoint(rt.ConnectionInfo)
	if ep == "" {
		return fmt.Errorf("no endpoint found for %s", rt.Name)
	}
	base := strings.TrimRight(c.TunnelURL, "/")
	if base == "" {
		base = DefaultTunnelURL
	}
	u := fmt.Sprintf("%s/tun/m/%s/keep-alive/", base, url.PathEscape(ep))
	hdrs := map[string]string{
		"X-Colab-Tunnel":       "Google",
		"X-Colab-Client-Agent": "colab-cli",
	}
	_, err := c.doURL(ctx, http.MethodGet, u, hdrs, nil, false)
	return err
}

// StartKeepAlive sends an immediate keep-alive ping and repeats every interval until ctx or stop.
func StartKeepAlive(ctx context.Context, cl *Client, rt Runtime, interval time.Duration) func() {
	if cl == nil || (cl.Token == "" && cl.TokenFunc == nil) || ExtractEndpoint(rt.ConnectionInfo) == "" {
		return func() {}
	}
	if interval <= 0 {
		interval = DefaultKeepAliveInterval
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pingKeepAlive(loopCtx, cl, rt)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-tick.C:
				pingKeepAlive(loopCtx, cl, rt)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

func pingKeepAlive(ctx context.Context, cl *Client, rt Runtime) {
	pctx, cancel := context.WithTimeout(ctx, keepAlivePingTimeout)
	defer cancel()
	_ = cl.KeepAlive(pctx, rt)
}
