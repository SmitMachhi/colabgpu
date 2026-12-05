// session.go persists and probes active local PQC HTTPS gateway sessions.
package colab

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/pqc"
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

func SessionPath(dir string) string {
	return filepath.Join(dir, "session.json")
}

func SaveSession(dir string, info ProxyInfo) {
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0700)
	if b, err := json.MarshalIndent(info, "", "  "); err == nil {
		_ = os.WriteFile(SessionPath(dir), b, 0600)
	}
}

func LoadSession(dir string) (ProxyInfo, bool) {
	raw, err := os.ReadFile(SessionPath(dir))
	if err != nil {
		return ProxyInfo{}, false
	}
	var info ProxyInfo
	if json.Unmarshal(raw, &info) != nil || info.LocalURL == "" {
		return ProxyInfo{}, false
	}
	return info, true
}

func RemoveSession(dir string) {
	if dir != "" {
		_ = os.Remove(SessionPath(dir))
	}
}

// ProbeLocalProxy checks a running PQC HTTPS proxy (via session.json) or HTTP test mock on port.
func ProbeLocalProxy(ctx context.Context, dir string, port int) (ProxyInfo, bool) {
	if sess, ok := LoadSession(dir); ok {
		if port <= 0 || strings.HasSuffix(sess.LocalURL, fmt.Sprintf(":%d", port)) {
			if live, ok := probeURL(ctx, sess.LocalURL, sess.APIKey, sess.CACertPath); ok {
				if sess.APIKey != "" && live.APIKey == "" {
					live.APIKey = sess.APIKey
				}
				return live, true
			}
		}
	}
	if port <= 0 {
		return ProxyInfo{}, false
	}
	return probeURL(ctx, fmt.Sprintf("http://127.0.0.1:%d", port), "", "")
}

// StopLocalProxy sends an authenticated stop signal to the local gateway if running.
func StopLocalProxy(ctx context.Context, dir string, port int) {
	targetURL, key, ca := fmt.Sprintf("http://127.0.0.1:%d", port), "", ""
	if sess, ok := LoadSession(dir); ok && (port <= 0 || strings.HasSuffix(sess.LocalURL, fmt.Sprintf(":%d", port))) {
		targetURL, key, ca = sess.LocalURL, sess.APIKey, sess.CACertPath
	}
	c := pqc.ClientHTTP("127.0.0.1", ca, 2*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(targetURL, "/")+"/_colabllm/stop", nil)
	if err != nil {
		return
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if resp, err := c.Do(req); err == nil {
		resp.Body.Close()
	}
	RemoveSession(dir)
}

func probeURL(ctx context.Context, baseURL, apiKey, caPath string) (ProxyInfo, bool) {
	c := pqc.ClientHTTP("127.0.0.1", caPath, time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/_colabllm/health", nil)
	if err != nil {
		return ProxyInfo{}, false
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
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
	if resp.TLS != nil && resp.TLS.Version == tls.VersionTLS13 {
		info.PQCGroup = "X25519MLKEM768 (PQC)"
	}
	return info, true
}
