// Package catalog holds runtime model metadata, live GPU routing, and hardware fit grading.
package catalog

import (
	"errors"
	"fmt"
	"strings"
)

type Model struct {
	ID          string `json:"id"`
	HFRepo      string `json:"hf_repo"`
	OllamaTag   string `json:"ollama_tag"`
	PipelineTag string `json:"pipeline_tag,omitempty"`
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
	m := strings.TrimSpace(mode)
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

// FitGrade scores whether m fits in gpuCode VRAM ("good"), needs offload ("ok"), or is heavy ("bad").
func FitGrade(m Model, gpuCode string) (grade, label string) {
	vram := ChipVRAMGB(gpuCode)
	if vram <= 0 {
		return "unknown", "-"
	}
	var needGB float64
	switch {
	case m.Q4Bytes > 0:
		needGB = float64(m.Q4Bytes) / 1e9
	case m.Params > 0:
		needGB = float64(m.Params) * 0.58 / 1e9
	default:
		return "unknown", "-"
	}
	if needGB <= float64(vram)*0.85 {
		return "good", "VRAM (fast)"
	}
	if needGB <= float64(vram)*2.6 {
		return "ok", "CPU+GPU offload"
	}
	return "bad", "heavy offload"
}
