// Package catalog holds runtime model metadata and live-eligible GPU routing.
package catalog

import (
	"errors"
	"fmt"
	"strings"
)

type Model struct {
	ID        string `json:"id"`
	HFRepo    string `json:"hf_repo"`
	OllamaTag string `json:"ollama_tag"`
	Params    int64  `json:"params,omitempty"`
	Downloads int    `json:"downloads"`
	Likes     int    `json:"likes"`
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
