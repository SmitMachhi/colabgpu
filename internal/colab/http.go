// http.go handles HTTP request/response mechanics for Colab REST endpoints.
package colab

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

func envTLSConfig(serverName string) *tls.Config {
	return pqc.ClientTLSConfig(serverName, "")
}

func envTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.IdleConnTimeout = 60 * time.Second
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.TLSClientConfig = envTLSConfig("")
	return tr
}

func (c *Client) authToken(ctx context.Context) string {
	if c.TokenFunc != nil {
		if fresh, err := c.TokenFunc(ctx); err == nil && strings.TrimSpace(fresh) != "" {
			return strings.TrimSpace(fresh)
		}
	}
	return c.Token
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any) ([]byte, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return c.doURL(ctx, method, base+path, nil, payload, true)
}

func (c *Client) doURL(ctx context.Context, method, fullURL string, extra map[string]string, payload any, sendProj bool) ([]byte, error) {
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, Transport: envTransport()}
	}
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.authToken(ctx))
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	if sendProj {
		if qp := strings.TrimSpace(c.QuotaProject); qp != "" {
			req.Header.Set("x-goog-user-project", qp)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", fullURL, err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	return nil, formatAPIError(resp.StatusCode, fullURL, raw)
}

func formatAPIError(code int, path string, raw []byte) error {
	msg := strings.TrimSpace(string(raw))
	var gErr struct {
		Error struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &gErr) == nil && strings.TrimSpace(gErr.Error.Message) != "" {
		msg = strings.TrimPrefix(strings.TrimSpace(gErr.Error.Status+": "+gErr.Error.Message), ": ")
	}
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return fmt.Errorf("HTTP %d from %s: %s (check login, colaboratory API, and --project)", code, path, msg)
	}
	return fmt.Errorf("HTTP %d from %s: %s", code, path, msg)
}
