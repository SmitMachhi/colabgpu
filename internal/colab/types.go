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
	RawTier        string
	EligibleGPUs   []string
	GPUShapes      map[string][]string
	EligibleTPUs   []string
	ActiveRuntimes []Runtime
}

// ParseEligibleGPUs extracts unique eligible GPU codes from /v1beta/runtimespecs JSON.
func ParseEligibleGPUs(raw []byte) ([]string, error) {
	gpus, _, _, err := ParseRuntimeSpecs(raw)
	return gpus, err
}

// ParseRuntimeSpecs extracts eligible GPUs, per-GPU memory shapes, and eligible TPUs.
func ParseRuntimeSpecs(raw []byte) (gpus []string, shapes map[string][]string, tpus []string, err error) {
	var resp struct {
		RuntimeSpecs []RuntimeSpec `json:"runtimeSpecs"`
	}
	if err = json.Unmarshal(raw, &resp); err != nil {
		return nil, nil, nil, fmt.Errorf("decode runtimespecs: %w", err)
	}
	shapes = make(map[string][]string)
	seenGPU, seenTPU := make(map[string]bool), make(map[string]bool)
	for _, s := range resp.RuntimeSpecs {
		if !s.Eligible {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(s.Key.Accelerator))
		if code == "" || code == "NONE" {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(s.Key.Variant)) {
		case "VARIANT_GPU":
			if !seenGPU[code] {
				seenGPU[code] = true
				gpus = append(gpus, code)
			}
			shapes[code] = addUniqueShape(shapes[code], formatShape(s.Key.Shape))
		case "VARIANT_TPU":
			if !seenTPU[code] {
				seenTPU[code] = true
				tpus = append(tpus, code)
			}
		}
	}
	return gpus, shapes, tpus, nil
}

func formatShape(shape string) string {
	switch strings.ToUpper(strings.TrimSpace(shape)) {
	case "SHAPE_HIGHMEM":
		return "High-RAM"
	case "SHAPE_STANDARD":
		return "Standard"
	default:
		return strings.TrimPrefix(strings.TrimSpace(shape), "SHAPE_")
	}
}

func addUniqueShape(list []string, s string) []string {
	if s == "" {
		return list
	}
	for _, cur := range list {
		if cur == s {
			return list
		}
	}
	if s == "Standard" {
		return append([]string{s}, list...)
	}
	return append(list, s)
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
