// http.go handles HTTP request/response mechanics for Colab REST endpoints.
package colab

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func envTLSConfig(serverName string) *tls.Config {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if p := strings.TrimSpace(os.Getenv("SSL_CERT_FILE")); p != "" {
		if pem, err := os.ReadFile(p); err == nil {
			_ = pool.AppendCertsFromPEM(pem)
		}
	}
	return &tls.Config{RootCAs: pool, ServerName: serverName}
}

func envTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = envTLSConfig("")
	return tr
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
	req.Header.Set("Authorization", "Bearer "+c.Token)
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
	if len(msg) > 160 {
		msg = msg[:160] + "..."
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return fmt.Errorf("HTTP %d from %s: %s (check login, colaboratory API, and --project)", code, path, msg)
	}
	return fmt.Errorf("HTTP %d from %s: %s", code, path, msg)
}
