// match.go estimates memory footprints for Hugging Face models and matches them to GPUs.
package hf

import (
	"math"
	"sort"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// FitMatch pairs a Hugging Face model with the best-value eligible GPU and estimated speed.
type FitMatch struct {
	ID        string
	ParamsB   float64
	SizeGB    float64
	ContextK  int
	Format    string
	FitKind   string
	BestGPU   catalog.GPU
	EstTPS    int
	Score     float64
	Downloads int
	Trending  float64
}

// MatchHardware filters Hugging Face models that fit the given eligible GPUs, ranked Best -> Worst.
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
			return out[i].FitKind == "GPU"
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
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
	if hasAnyKeyword(m, []string{"mlx", "coreml", "onnx", "openvino"}, true) {
		return FitMatch{}, false
	}
	paramsB, sizeGB, ctxK, format, ok := estimateModelSize(m)
	if !ok || paramsB < 2.0 {
		return FitMatch{}, false
	}
	moe := hasAnyKeyword(m, []string{"moe", "-a", "mixtral", "deepseek-v", "glm-5"}, false)
	var bestGPU catalog.GPU
	bestFit, bestTPS := "", 0
	for _, g := range gpus {
		fit := ""
		if sizeGB*1.15 <= float64(g.VRAMGB) {
			fit = "GPU"
		} else if moe && sizeGB <= float64(g.VRAMGB)+float64(g.RAMGB)*0.75 {
			fit = "GPU+RAM"
		}
		if fit == "" {
			continue
		}
		tps := catalog.EstimateTPS(g, sizeGB, fit)
		if betterFit(fit, bestFit, tps, bestTPS, g.CUPerHour, bestGPU.CUPerHour) {
			bestGPU, bestFit, bestTPS = g, fit, tps
		}
	}
	if bestFit == "" {
		return FitMatch{}, false
	}
	score := rankScore(m, paramsB, bestFit, bestTPS)
	return FitMatch{m.ID, paramsB, sizeGB, ctxK, format, bestFit, bestGPU, bestTPS, score, m.Downloads, m.TrendingScore}, true
}

func betterFit(candFit, bestFit string, candTPS, bestTPS int, candCU, bestCU float64) bool {
	if bestFit == "" {
		return true
	}
	if candFit != bestFit {
		return candFit == "GPU"
	}
	candFast, bestFast := candTPS >= 25, bestTPS >= 25
	if candFast != bestFast {
		return candFast
	}
	if candFast {
		return candCU < bestCU
	}
	if candTPS != bestTPS {
		return candTPS > bestTPS
	}
	return candCU < bestCU
}

func rankScore(m Model, paramsB float64, fitKind string, tps int) float64 {
	score := math.Log2(paramsB+1)*12.0 + math.Min(float64(tps), 80.0)*0.25
	score += math.Log10(float64(m.Downloads)+10)*4.0 + math.Log10(math.Max(m.TrendingScore, 0)+10)*6.0
	if fitKind == "GPU" {
		score += 40.0
	}
	low := strings.ToLower(m.ID)
	for _, kw := range []string{"instruct", "coder", "chat", "-it", "r1", "thinking", "flash"} {
		if strings.Contains(low, kw) {
			score += 8.0
			break
		}
	}
	return score
}

func estimateModelSize(m Model) (float64, float64, int, string, bool) {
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
		return paramsB, nativeGB, 0, nativeFmt, true
	}
	return 0, 0, 0, "", false
}

func safetensorsNativeGB(st *SafetensorsInfo) (float64, string) {
	var totalBytes float64
	hasFP8, has4Bit := false, false
	for dtype, count := range st.Parameters {
		u := strings.ToUpper(dtype)
		bpp := 2.0
		if u == "F32" {
			bpp = 4.0
		} else if strings.Contains(u, "8") {
			bpp, hasFP8 = 1.0, true
		} else if strings.Contains(u, "4") {
			bpp, has4Bit = 0.5, true
		}
		totalBytes += float64(count) * bpp
	}
	if totalBytes <= 0 {
		totalBytes = float64(st.Total) * 2
	}
	if has4Bit {
		return totalBytes / 1e9, "4-bit"
	}
	if hasFP8 {
		return totalBytes / 1e9, "FP8"
	}
	return totalBytes / 1e9, "BF16"
}

func hasAnyKeyword(m Model, kws []string, exactTagOnly bool) bool {
	low := strings.ToLower(m.ID)
	for _, kw := range kws {
		if strings.Contains(low, kw) {
			return true
		}
		for _, tag := range m.Tags {
			if strings.EqualFold(tag, kw) && (exactTagOnly || kw == "moe") {
				return true
			}
		}
	}
	return false
}
