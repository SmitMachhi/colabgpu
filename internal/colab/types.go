// types.go holds Colab REST API payloads and pure parsing helpers.
package colab

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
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

type UnlockedSpec struct {
	Variant     string   `json:"variant"`
	Accelerator string   `json:"accelerator"`
	Shapes      []string `json:"shapes"`
}

type CCUInfo struct {
	CurrentBalance        float64  `json:"currentBalance"`
	ConsumptionRateHourly float64  `json:"consumptionRateHourly"`
	AssignmentsCount      int      `json:"assignmentsCount"`
	EligibleGPUs          []string `json:"eligibleGpus,omitempty"`
	EligibleTPUs          []string `json:"eligibleTpus,omitempty"`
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
	Specs          []UnlockedSpec
	EligibleGPUs   []string
	EligibleTPUs   []string
	ActiveRuntimes []Runtime
	CCU            *CCUInfo
	CCUError       string
}

// ParseRuntimeSpecs preserves all eligible /v1beta/runtimespecs grouped by variant+accelerator.
func ParseRuntimeSpecs(raw []byte) (specs []UnlockedSpec, gpus, tpus []string, err error) {
	var resp struct {
		RuntimeSpecs []RuntimeSpec `json:"runtimeSpecs"`
	}
	if err = json.Unmarshal(raw, &resp); err != nil {
		return nil, nil, nil, fmt.Errorf("decode runtimespecs: %w", err)
	}
	idxMap := make(map[string]int)
	seenGPU, seenTPU := make(map[string]bool), make(map[string]bool)
	for _, s := range resp.RuntimeSpecs {
		if !s.Eligible {
			continue
		}
		variant := strings.ToUpper(strings.TrimSpace(s.Key.Variant))
		accel := strings.ToUpper(strings.TrimSpace(s.Key.Accelerator))
		shape := strings.TrimSpace(s.Key.Shape)
		specs = appendUnlockedSpec(specs, idxMap, variant, accel, shape)
		if variant == "VARIANT_GPU" && accel != "" && accel != "NONE" && !seenGPU[accel] {
			seenGPU[accel], gpus = true, append(gpus, accel)
		} else if variant == "VARIANT_TPU" && accel != "" && accel != "NONE" && !seenTPU[accel] {
			seenTPU[accel], tpus = true, append(tpus, accel)
		}
	}
	sort.SliceStable(gpus, func(i, j int) bool {
		return gpuRank(gpus[i]) < gpuRank(gpus[j])
	})
	return specs, gpus, tpus, nil
}

func gpuRank(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "G4":
		return 0
	case "H100":
		return 1
	case "A100":
		return 2
	case "L4":
		return 3
	case "T4":
		return 4
	default:
		return 99
	}
}

func appendUnlockedSpec(specs []UnlockedSpec, idx map[string]int, variant, accel, shape string) []UnlockedSpec {
	key := variant + "|" + accel
	if i, ok := idx[key]; ok {
		specs[i].Shapes = addUniqueString(specs[i].Shapes, shape)
		return specs
	}
	idx[key] = len(specs)
	var shapes []string
	if shape != "" {
		shapes = []string{shape}
	}
	return append(specs, UnlockedSpec{Variant: variant, Accelerator: accel, Shapes: shapes})
}

// ShapesForGPU returns memory shapes to try for an eligible GPU, preferring SHAPE_HIGHMEM first.
func ShapesForGPU(specs []UnlockedSpec, gpu string) []string {
	for _, s := range specs {
		if s.Variant == "VARIANT_GPU" && strings.EqualFold(s.Accelerator, gpu) {
			for _, sh := range s.Shapes {
				if sh == "SHAPE_HIGHMEM" {
					return []string{"SHAPE_HIGHMEM", "SHAPE_STANDARD"}
				}
			}
		}
	}
	return []string{"SHAPE_STANDARD"}
}

func addUniqueString(list []string, s string) []string {
	if s == "" {
		return list
	}
	for _, cur := range list {
		if cur == s {
			return list
		}
	}
	return append(list, s)
}

// ParseCCUInfo decodes /tun/m/ccu-info JSON after stripping Colab's optional XSSI prefix.
func ParseCCUInfo(raw []byte) (CCUInfo, error) {
	trimmed := bytes.TrimSpace(raw)
	trimmed = bytes.TrimPrefix(trimmed, []byte(")]}'\n"))
	trimmed = bytes.TrimPrefix(trimmed, []byte(")]}'"))
	var info CCUInfo
	if err := json.Unmarshal(bytes.TrimSpace(trimmed), &info); err != nil {
		return CCUInfo{}, fmt.Errorf("decode ccu-info: %w", err)
	}
	return info, nil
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
