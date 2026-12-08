// session.go persists and probes active local PQC HTTPS gateway sessions.
package colab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

const InternalWarmupHeader = "X-Colabgpu-Internal"

func isWarmupReq(r *http.Request) bool {
	return r != nil && r.Header.Get(InternalWarmupHeader) == "warmup"
}

type ProxyInfo struct {
	Model           string     `json:"model"`
	RemoteModel     string     `json:"remote_model"`
	Engine          EngineKind `json:"engine,omitempty"`
	GPU             string     `json:"gpu"`
	Shape           string     `json:"shape,omitempty"`
	RuntimeName     string     `json:"runtime_name"`
	LocalURL        string     `json:"local_url"`
	BaseURL         string     `json:"base_url,omitempty"`
	APIKey          string     `json:"api_key,omitempty"`
	CACertPath      string     `json:"ca_cert_path,omitempty"`
	PQCGroup        string     `json:"pqc_group,omitempty"`
	ContextSize     int        `json:"context_size,omitempty"`
	Parallel        int        `json:"parallel,omitempty"`
	Vision          bool       `json:"vision,omitempty"`
	UseSubpathProxy bool       `json:"use_subpath_proxy,omitempty"`
	RemotePort      int        `json:"remote_port,omitempty"`
	LastTPS         float64    `json:"last_tps,omitempty"`
	Warming         bool       `json:"warming,omitempty"`
	TPSHistory      []float64  `json:"tps_history,omitempty"`
	Balance         float64    `json:"ccu_balance,omitempty"`
	BurnRate        float64    `json:"ccu_burn_rate,omitempty"`
	StartedAt       time.Time  `json:"started_at"`
}

func sessionPath(dir string) string {
	return filepath.Join(dir, "session.json")
}

func saveSession(dir string, info ProxyInfo) {
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0700)
	if b, err := json.MarshalIndent(info, "", "  "); err == nil {
		_ = os.WriteFile(sessionPath(dir), b, 0600)
	}
}

func LoadSession(dir string) (ProxyInfo, bool) {
	raw, err := os.ReadFile(sessionPath(dir))
	if err != nil {
		return ProxyInfo{}, false
	}
	var info ProxyInfo
	if json.Unmarshal(raw, &info) != nil || info.LocalURL == "" {
		return ProxyInfo{}, false
	}
	return info, true
}

func removeSession(dir string) {
	if dir != "" {
		_ = os.Remove(sessionPath(dir))
	}
}

// ProbeLocalProxy checks a running PQC HTTPS proxy recorded in session.json.
func ProbeLocalProxy(ctx context.Context, dir string, port int) (ProxyInfo, bool) {
	sess, ok := LoadSession(dir)
	if !ok || (port > 0 && !strings.HasSuffix(sess.LocalURL, fmt.Sprintf(":%d", port))) {
		return ProxyInfo{}, false
	}
	live, ok := probeURL(ctx, sess.LocalURL, sess.APIKey, sess.CACertPath)
	if !ok {
		return ProxyInfo{}, false
	}
	if sess.APIKey != "" && live.APIKey == "" {
		live.APIKey = sess.APIKey
	}
	if live.CACertPath == "" {
		live.CACertPath = sess.CACertPath
	}
	return live, true
}

// StopLocalProxy sends an authenticated stop signal to a running local PQC gateway.
func StopLocalProxy(ctx context.Context, dir string, port int) bool {
	sess, ok := LoadSession(dir)
	if !ok || (port > 0 && !strings.HasSuffix(sess.LocalURL, fmt.Sprintf(":%d", port))) {
		return false
	}
	c := pqc.ClientHTTP("127.0.0.1", sess.CACertPath, 2*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(sess.LocalURL, "/")+"/_colabgpu/stop", nil)
	if err != nil {
		return false
	}
	if sess.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+sess.APIKey)
	}
	stopped := false
	resp, doErr := c.Do(req)
	if doErr == nil {
		stopped = resp.StatusCode >= 200 && resp.StatusCode < 300
		resp.Body.Close()
	}
	if stopped || doErr != nil {
		removeSession(dir)
	}
	return stopped
}

func probeURL(ctx context.Context, baseURL, apiKey, caPath string) (ProxyInfo, bool) {
	c := pqc.ClientHTTP("127.0.0.1", caPath, time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/_colabgpu/health", nil)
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
	if resp.TLS != nil {
		info.PQCGroup = pqc.GroupName(resp.TLS.CurveID)
	}
	return info, true
}
