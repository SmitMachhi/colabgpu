// types.go holds Colab REST API payloads and pure parsing helpers.
package colab

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

type Subscription struct {
	Name string `json:"name"`
	Tier string `json:"tier"`
}

type RuntimeSpecKey struct {
	Variant     string `json:"variant"`
	Accelerator string `json:"accelerator"`
	Shape       string `json:"shape"`
}

type RuntimeSpec struct {
	Key      RuntimeSpecKey `json:"key"`
	Eligible bool           `json:"eligible"`
}

type ConnectionInfo struct {
	URL        string `json:"url"`
	Token      string `json:"token"`
	ExpireTime string `json:"expireTime"`
}

type Runtime struct {
	Name           string         `json:"name"`
	RuntimeSpec    RuntimeSpecKey `json:"runtimeSpec"`
	ConnectionInfo ConnectionInfo `json:"connectionInfo"`
	Version        string         `json:"version"`
}

type AccountStatus struct {
	Tier           string
	EligibleGPUs   []string
	ActiveRuntimes []Runtime
}

// ParseEligibleGPUs extracts unique eligible GPU codes from /v1beta/runtimespecs JSON.
func ParseEligibleGPUs(raw []byte) ([]string, error) {
	var resp struct {
		RuntimeSpecs []RuntimeSpec `json:"runtimeSpecs"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode runtimespecs: %w", err)
	}
	seen := make(map[string]bool)
	var gpus []string
	for _, s := range resp.RuntimeSpecs {
		if !s.Eligible || !strings.EqualFold(s.Key.Variant, "VARIANT_GPU") {
			continue
		}
		if code := strings.ToUpper(strings.TrimSpace(s.Key.Accelerator)); code != "" && code != "NONE" && !seen[code] {
			seen[code] = true
			gpus = append(gpus, code)
		}
	}
	return gpus, nil
}

// PortProxyURL rewrites Colab's 8080-* host to expose remotePort cleanly.
func PortProxyURL(baseURL string, remotePort int) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid runtime URL %q", baseURL)
	}
	if remotePort > 0 && strings.HasPrefix(u.Host, "8080-") {
		u.Host = fmt.Sprintf("%d-%s", remotePort, strings.TrimPrefix(u.Host, "8080-"))
	}
	return u.String(), nil
}

func normalizeTier(s string) string {
	u := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "SUBSCRIPTION_TIER_")
	if u == "" || u == "UNSPECIFIED" || u == "NONE" {
		return "FREE"
	}
	return u
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = (b[6]&0x0f)|0x40, (b[8]&0x3f)|0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
