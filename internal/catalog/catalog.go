// catalog.go holds the pure hardware-to-model catalog and matching logic.
// Zero I/O, zero network calls, zero mutable global state.
package catalog

import (
	"math"
	"sort"
	"strings"
)

type GPU struct {
	Code         string
	Name         string
	VRAMGB       int
	RAMGB        int
	CUPerHour    float64
	BandwidthGBs float64
}

type ModelSpec struct {
	ID           string
	HFRepo       string
	Name         string
	Params       string
	Quant        string
	MinVRAMGB    int
	MinTotalGB   int
	ContextK     int
	EstTokPerSec int
	Engine       string
	Notes        string
}

type ModelMatch struct {
	Model   ModelSpec
	BestGPU GPU
}

// PlanInfo summarizes the user's Google AI / Colab subscription tier.
type PlanInfo struct {
	Name, Allowance string
}

// DescribePlan maps a Colab subscription tier and CU balance to a readable plan summary.
func DescribePlan(tier string, balance float64) PlanInfo {
	if tier == "SIMULATED" {
		return PlanInfo{"Preview", "offline sim"}
	}
	if balance > 1200 {
		return PlanInfo{"AI Ultra 20x", "2,000 CU / mo"}
	}
	if balance > 300 {
		return PlanInfo{"AI Ultra 5x", "1,000 CU / mo"}
	}
	if tier == "PRO_PLUS" || tier == "PRO" || balance > 0 {
		return PlanInfo{"Google AI Pro", "200 CU / mo"}
	}
	return PlanInfo{"Colab Free", "0 CU · basic"}
}

func gpuCatalog() []GPU {
	return []GPU{
		{"T4", "Tesla T4", 16, 51, 1.96, 320},
		{"L4", "Ada L4", 24, 53, 4.82, 300},
		{"A100", "Ampere A100", 80, 167, 11.77, 2039},
		{"H100", "Hopper H100", 80, 167, 18.05, 3350},
		{"G4", "RTX PRO 6000 Blackwell", 96, 176, 10.05, 1792},
	}
}

// Models returns the curated catalog of runnable open-weight LLM presets.
func Models() []ModelSpec {
	return []ModelSpec{
		{"glm-5.3-flash-4.05bpw", "glm-5.3-flash", "GLM-5.3-Flash Abliterated", "321B-A18B", "EXL3 4.05 bpw",
			96, 190, 131, 72, "Maya+DF2", "153.8 GiB weights + KV"},
		{"glm-5.3-flash-3.05bpw", "glm-5.3-flash", "GLM-5.3-Flash Abliterated", "321B-A18B", "EXL3 3.05 bpw",
			96, 170, 131, 89, "Maya+DF2", "117.5 GiB weights + KV"},
		{"glm-5.3-flash-2.51bpw", "glm-5.3-flash", "GLM-5.3-Flash Abliterated", "321B-A18B", "EXL3 2.51 bpw",
			96, 150, 131, 102, "Maya+DF2", "Default G4 tier (98.1 GiB)"},
		{"qwen3-coder-70b-q4", "Qwen/Qwen3-Coder-70B-Instruct", "Qwen3-Coder 70B", "70B", "Q4_K_M",
			44, 56, 128, 38, "vLLM", "70B coding model"},
		{"llama-3.3-70b-q4", "meta-llama/Llama-3.3-70B-Instruct", "Llama 3.3 70B Instruct", "70B", "Q4_K_M",
			42, 54, 128, 40, "vLLM", "General 70B model"},
		{"qwen2.5-coder-32b-q4", "Qwen/Qwen2.5-Coder-32B-Instruct-GGUF", "Qwen2.5-Coder 32B", "32B", "Q4_K_M",
			20, 26, 64, 38, "llama.cpp", "Mid-tier coding model"},
		{"deepseek-r1-distill-32b-q4", "unsloth/DeepSeek-R1-Distill-Qwen-32B-GGUF", "DeepSeek-R1 Distill 32B", "32B", "Q4_K_M",
			20, 26, 64, 38, "llama.cpp", "Reasoning 32B model"},
		{"qwen2.5-coder-14b-q4", "Qwen/Qwen2.5-Coder-14B-Instruct-GGUF", "Qwen2.5-Coder 14B", "14B", "Q4_K_M",
			10, 14, 32, 45, "llama.cpp", "Entry T4 tier"},
		{"gemma-3-12b-q4", "unsloth/gemma-3-12b-it-GGUF", "Gemma 3 12B", "12B", "Q4_K_M",
			9, 12, 128, 50, "llama.cpp", "Long-context 12B for T4+"},
	}
}

// LookupModel finds a curated model preset by ID (case-insensitive).
func LookupModel(id string) (ModelSpec, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, m := range Models() {
		if strings.ToLower(m.ID) == want {
			return m, true
		}
	}
	return ModelSpec{}, false
}

// LookupGPU finds a Colab GPU specification by its uppercase or lowercase code.
func LookupGPU(code string) (GPU, bool) {
	want := strings.ToUpper(strings.TrimSpace(code))
	for _, g := range gpuCatalog() {
		if g.Code == want {
			return g, true
		}
	}
	return GPU{}, false
}

// ParseGPUList splits a comma-separated GPU list into unique uppercase codes.
func ParseGPUList(s string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, p := range strings.Split(s, ",") {
		if code := strings.ToUpper(strings.TrimSpace(p)); code != "" && !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
	}
	return out
}

// HoursRemaining estimates runtime hours left for a Compute Unit balance and rate.
func HoursRemaining(balance, cuPerHour float64) float64 {
	if balance <= 0 || cuPerHour <= 0 {
		return 0
	}
	return balance / cuPerHour
}

// EstimateTPS computes approximate single-user decode speed from GPU memory bandwidth.
func EstimateTPS(g GPU, sizeGB float64, fitKind string) int {
	if sizeGB <= 0 || g.BandwidthGBs <= 0 {
		return 0
	}
	if fitKind == "GPU+RAM" {
		active := sizeGB * 0.25
		if active < 1 {
			active = 1
		}
		return max(1, int(math.Round(120.0/active)))
	}
	return max(1, int(math.Round((g.BandwidthGBs*0.68)/sizeGB)))
}

// MatchModels returns catalog models that fit the given eligible GPU codes.
func MatchModels(eligibleGPUCodes []string) []ModelMatch {
	var gpus []GPU
	seen := make(map[string]bool)
	for _, code := range eligibleGPUCodes {
		g, ok := LookupGPU(code)
		if ok && !seen[g.Code] {
			seen[g.Code] = true
			gpus = append(gpus, g)
		}
	}

	var matches []ModelMatch
	for _, m := range Models() {
		var best GPU
		found := false
		for _, g := range gpus {
			if g.VRAMGB < m.MinVRAMGB || (g.VRAMGB+g.RAMGB) < m.MinTotalGB {
				continue
			}
			if !found || g.CUPerHour < best.CUPerHour {
				best = g
				found = true
			}
		}
		if found {
			matches = append(matches, ModelMatch{Model: m, BestGPU: best})
		}
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Model.MinVRAMGB != matches[j].Model.MinVRAMGB {
			return matches[i].Model.MinVRAMGB > matches[j].Model.MinVRAMGB
		}
		return matches[i].Model.EstTokPerSec > matches[j].Model.EstTokPerSec
	})
	return matches
}
