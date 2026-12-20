// port_token.go fetches port-scoped Colab runtime proxy tokens via /tun/m/runtime-proxy-token.
package colab

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ExtractEndpoint returns Colab's endpoint ID (e.g. gpu-l4-...) from the JWT aud claim or URL host.
func ExtractEndpoint(conn ConnectionInfo) string {
	if parts := strings.Split(strings.TrimSpace(conn.Token), "."); len(parts) == 3 {
		if raw, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var c struct {
				Aud string `json:"aud"`
			}
			if json.Unmarshal(raw, &c) == nil && strings.TrimSpace(c.Aud) != "" {
				return strings.TrimSpace(c.Aud)
			}
		}
	}
	if u, err := url.Parse(strings.TrimSpace(conn.URL)); err == nil && u.Host != "" {
		h := stripPortPrefix(u.Host)
		if i := strings.Index(h, "-c."); i > 0 {
			return h[:i]
		}
		if i := strings.Index(h, "."); i > 0 {
			return h[:i]
		}
	}
	return ""
}

func stripPortPrefix(host string) string {
	i := strings.IndexByte(host, '-')
	if i <= 0 {
		return host
	}
	for j := 0; j < i; j++ {
		if host[j] < '0' || host[j] > '9' {
			return host
		}
	}
	return host[i+1:]
}

// FetchPortProxyToken requests a Colab runtime proxy token scoped to a non-8080 port (e.g. 8000).
func (c *Client) FetchPortProxyToken(ctx context.Context, rt Runtime, port int) (ConnectionInfo, error) {
	if c == nil || (c.Token == "" && c.TokenFunc == nil) {
		return ConnectionInfo{}, fmt.Errorf("missing colab auth token")
	}
	ep := ExtractEndpoint(rt.ConnectionInfo)
	if ep == "" {
		return ConnectionInfo{}, fmt.Errorf("no endpoint found for %s", rt.Name)
	}
	base := strings.TrimRight(c.TunnelURL, "/")
	if base == "" {
		base = DefaultTunnelURL
	}
	u := fmt.Sprintf("%s/tun/m/runtime-proxy-token?endpoint=%s&port=%d&authuser=0", base, url.QueryEscape(ep), port)
	raw, err := c.doURL(ctx, http.MethodGet, u, map[string]string{"X-Colab-Client-Agent": "colab-cli"}, nil, false)
	if err != nil {
		return ConnectionInfo{}, err
	}
	trimmed := bytes.TrimPrefix(bytes.TrimPrefix(bytes.TrimSpace(raw), []byte(")]}'\n")), []byte(")]}'"))
	var res struct {
		Token   string `json:"token"`
		URL     string `json:"url"`
		Expires int    `json:"tokenExpiresInSeconds"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(trimmed), &res); err != nil || res.Token == "" || res.URL == "" {
		return ConnectionInfo{}, fmt.Errorf("invalid port proxy token response")
	}
	exp := ""
	if res.Expires > 0 {
		exp = time.Now().Add(time.Duration(res.Expires) * time.Second).UTC().Format(time.RFC3339)
	}
	return ConnectionInfo{URL: res.URL, Token: res.Token, ExpireTime: exp}, nil
}

func resolveTargetURL(raw string, port int, subpath bool) (string, error) {
	if port <= 0 {
		port = 8000
	}
	if subpath {
		return fmt.Sprintf("%s/proxy/%d", strings.TrimRight(strings.TrimSpace(raw), "/"), port), nil
	}
	return portProxyURL(raw, port)
}
