// Package catalog holds runtime model metadata, live GPU routing, and hardware fit grading.
package catalog

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

type Model struct {
	ID          string `json:"id"`
	HFRepo      string `json:"hf_repo"`
	PipelineTag string `json:"pipeline_tag,omitempty"`
	Gated       bool   `json:"gated,omitempty"`
	IsNinfer    bool   `json:"is_ninfer,omitempty"`
	Params      int64  `json:"params,omitempty"`
	Q4Bytes     int64  `json:"q4_bytes,omitempty"`
	Downloads   int    `json:"downloads"`
	Likes       int    `json:"likes"`
}

type ModelFit struct {
	Model       Model   `json:"model"`
	BestGPU     string  `json:"best_gpu"`
	MeasuredTPS float64 `json:"measured_tps,omitempty"`
}

// RouteGPU selects either the first live eligible GPU ("auto" / "") or an exact eligible code.
func RouteGPU(mode string, eligible []string) (string, error) {
	if len(eligible) == 0 {
		return "", errors.New("no eligible GPUs reported by Colab")
	}
	m := NormalizeGPUCode(mode)
	if m == "" || strings.EqualFold(m, "auto") {
		return eligible[0], nil
	}
	for _, g := range eligible {
		if strings.EqualFold(g, m) {
			return g, nil
		}
	}
	return "", fmt.Errorf("GPU %q not in eligible Colab GPUs (%s)", mode, strings.Join(eligible, ", "))
}

// ChipDisplayName returns the human-familiar GPU name for a Colab accelerator code.
func ChipDisplayName(code string) string {
	c := strings.TrimSpace(code)
	if strings.EqualFold(c, "G4") {
		return "RTX PRO 6000"
	}
	return c
}

// NormalizeGPUCode maps familiar aliases like "rtx6000" or "RTX PRO 6000" to Colab codes.
func NormalizeGPUCode(input string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(input)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	switch b.String() {
	case "g4", "rtx6000", "rtxpro6000", "pro6000", "blackwell":
		return "G4"
	case "h100", "nvidiah100", "hopper":
		return "H100"
	case "a100", "nvidiaa100":
		return "A100"
	case "l4", "nvidial4":
		return "L4"
	case "t4", "nvidiat4":
		return "T4"
	default:
		return strings.TrimSpace(input)
	}
}

// ChipVRAMGB returns hardware VRAM in GB for official NVIDIA accelerator codes reported by Colab.
func ChipVRAMGB(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "G4":
		return 96
	case "H100", "A100":
		return 80
	case "L4":
		return 24
	case "T4":
		return 16
	default:
		return 0
	}
}

// FitGrade scores whether Q4 GGUF bytes fit in gpuCode VRAM without prebaked size guesses.
func FitGrade(m Model, gpuCode string) (grade, label string) {
	vram := ChipVRAMGB(gpuCode)
	if vram <= 0 || m.Q4Bytes <= 0 {
		return "unknown", "size unknown"
	}
	needGB := float64(m.Q4Bytes) / 1e9
	if needGB <= float64(vram)*0.85 {
		return "good", "VRAM (fast)"
	}
	if needGB <= float64(vram)*1.6 {
		return "ok", "CPU+GPU offload"
	}
	return "bad", "heavy offload"
}

// OrderGPUsForModel sorts eligible GPUs by lowest CU burn that fits needBytes in VRAM, then strongest offload.
func OrderGPUsForModel(eligible []string, needBytes int64) []string {
	cp := append([]string(nil), eligible...)
	if len(cp) <= 1 || needBytes <= 0 {
		return cp
	}
	var fits, offload []string
	for _, g := range cp {
		if v := ChipVRAMGB(g); v > 0 && float64(needBytes) <= float64(v)*1e9*0.85 {
			fits = append(fits, g)
		} else {
			offload = append(offload, g)
		}
	}
	sort.SliceStable(fits, func(i, j int) bool {
		vi, vj := ChipVRAMGB(fits[i]), ChipVRAMGB(fits[j])
		if vi != vj {
			return vi < vj
		}
		return gpuCostRank(fits[i]) < gpuCostRank(fits[j])
	})
	sort.SliceStable(offload, func(i, j int) bool {
		vi, vj := ChipVRAMGB(offload[i]), ChipVRAMGB(offload[j])
		if vi != vj {
			return vi > vj
		}
		return gpuCostRank(offload[i]) > gpuCostRank(offload[j])
	})
	return append(fits, offload...)
}

func gpuCostRank(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "T4":
		return 1
	case "L4":
		return 2
	case "A100":
		return 3
	case "H100":
		return 4
	case "G4":
		return 5
	default:
		return 99
	}
}
