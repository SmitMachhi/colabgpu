// match.go estimates memory footprints for Hugging Face models and matches them to GPUs.
package hf

import (
	"sort"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// FitMatch pairs a Hugging Face model with the best-value eligible GPU.
type FitMatch struct {
	ID        string
	ParamsB   float64
	SizeGB    float64
	ContextK  int
	Format    string
	FitKind   string
	BestGPU   catalog.GPU
	Downloads int
	Trending  float64
}

// MatchHardware filters Hugging Face models that fit the given eligible GPUs.
func MatchHardware(models []Model, eligibleGPUCodes []string, maxResults int) []FitMatch {
	gpus := resolveGPUs(eligibleGPUCodes)
	if len(gpus) == 0 {
		return nil
	}
	if maxResults <= 0 {
		maxResults = 10
	}
	var out []FitMatch
	for _, m := range models {
		if match, ok := matchOne(m, gpus); ok {
			out = append(out, match)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].FitKind != out[j].FitKind {
			return out[i].FitKind == "VRAM"
		}
		if out[i].Trending != out[j].Trending {
			return out[i].Trending > out[j].Trending
		}
		return out[i].Downloads > out[j].Downloads
	})
	if len(out) > maxResults {
		out = out[:maxResults]
	}
	return out
}

func resolveGPUs(codes []string) []catalog.GPU {
	var out []catalog.GPU
	seen := make(map[string]bool)
	for _, c := range codes {
		if g, ok := catalog.LookupGPU(c); ok && !seen[g.Code] {
			seen[g.Code] = true
			out = append(out, g)
		}
	}
	return out
}

func matchOne(m Model, gpus []catalog.GPU) (FitMatch, bool) {
	if isUnsupported(m) {
		return FitMatch{}, false
	}
	paramsB, sizeGB, ctxK, format, ok := estimateModelSize(m, gpus)
	if !ok || paramsB < 1.0 {
		return FitMatch{}, false
	}
	moe := isMoE(m)
	var bestGPU catalog.GPU
	bestFit := ""
	for _, g := range gpus {
		fit := ""
		if sizeGB*1.15 <= float64(g.VRAMGB) {
			fit = "VRAM"
		} else if moe && sizeGB <= float64(g.VRAMGB)+float64(g.RAMGB)*0.75 {
			fit = "VRAM+RAM"
		}
		if fit == "" {
			continue
		}
		if bestFit == "" || (bestFit != "VRAM" && fit == "VRAM") || (fit == bestFit && g.CUPerHour < bestGPU.CUPerHour) {
			bestGPU, bestFit = g, fit
		}
	}
	if bestFit == "" {
		return FitMatch{}, false
	}
	return FitMatch{m.ID, paramsB, sizeGB, ctxK, format, bestFit, bestGPU, m.Downloads, m.TrendingScore}, true
}

func estimateModelSize(m Model, gpus []catalog.GPU) (float64, float64, int, string, bool) {
	if m.GGUF != nil && m.GGUF.Total > 0 {
		paramsB := float64(m.GGUF.Total) / 1e9
		ctxK := m.GGUF.ContextLength / 1024
		sizeGB := paramsB * 0.58
		if m.GGUF.TotalFileSize > 0 && float64(m.GGUF.TotalFileSize) <= float64(m.GGUF.Total)*1.2 {
			sizeGB = float64(m.GGUF.TotalFileSize) / 1e9
		}
		return paramsB, sizeGB, ctxK, "GGUF", true
	}
	if m.Safetensors != nil && m.Safetensors.Total > 0 {
		paramsB := float64(m.Safetensors.Total) / 1e9
		nativeGB, nativeFmt := safetensorsNativeGB(m.Safetensors)
		for _, g := range gpus {
			if nativeGB*1.15 <= float64(g.VRAMGB) {
				return paramsB, nativeGB, 0, nativeFmt, true
			}
		}
		return paramsB, paramsB * 0.58, 0, "Q4 est", true
	}
	return 0, 0, 0, "", false
}

func safetensorsNativeGB(st *SafetensorsInfo) (float64, string) {
	var totalBytes float64
	hasFP8 := false
	for dtype, count := range st.Parameters {
		u := strings.ToUpper(dtype)
		bpp := 2.0
		switch {
		case u == "F32":
			bpp = 4.0
		case strings.Contains(u, "8"):
			bpp = 1.0
			hasFP8 = true
		case strings.Contains(u, "4"):
			bpp = 0.5
		}
		totalBytes += float64(count) * bpp
	}
	if totalBytes <= 0 {
		totalBytes = float64(st.Total) * 2
	}
	fmtLabel := "BF16"
	if hasFP8 {
		fmtLabel = "FP8"
	}
	return totalBytes / 1e9, fmtLabel
}

func isUnsupported(m Model) bool {
	lowerID := strings.ToLower(m.ID)
	for _, bad := range []string{"mlx", "coreml", "onnx", "openvino"} {
		if strings.Contains(lowerID, bad) {
			return true
		}
		for _, tag := range m.Tags {
			if strings.EqualFold(tag, bad) {
				return true
			}
		}
	}
	return false
}

func isMoE(m Model) bool {
	lowerID := strings.ToLower(m.ID)
	for _, kw := range []string{"moe", "-a", "mixtral", "deepseek-v", "glm-5"} {
		if strings.Contains(lowerID, kw) {
			return true
		}
	}
	for _, tag := range m.Tags {
		if strings.EqualFold(tag, "moe") {
			return true
		}
	}
	return false
}
