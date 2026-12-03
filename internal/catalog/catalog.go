// Package catalog holds Colab GPU specs, verified open-weight models, TPS estimation, and routing.
package catalog

import "strings"

type GPU struct {
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	VRAMGB       int     `json:"vram_gb"`
	BandwidthGBs float64 `json:"bandwidth_gbs"`
	CUPerHour    float64 `json:"cu_per_hour"`
}

type Model struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	OllamaTag string  `json:"ollama_tag"`
	HFRepo    string  `json:"hf_repo"`
	Note      string  `json:"note"`
	SizeGB    float64 `json:"size_gb"`
	MinVRAMGB int     `json:"min_vram_gb"`
	ContextK  int     `json:"context_k"`
	Downloads int     `json:"downloads,omitempty"`
	Source    string  `json:"source,omitempty"`
}

type ModelFit struct {
	Model    Model `json:"model"`
	BestGPU  GPU   `json:"best_gpu"`
	EstTPS   int   `json:"est_tps"`
	Measured bool  `json:"measured"`
}

var gpus = []GPU{
	{"G4", "RTX PRO 6000 Blackwell", 96, 1792, 10.05},
	{"H100", "Hopper H100", 80, 3350, 18.05},
	{"A100", "Ampere A100", 80, 1935, 11.77},
	{"L4", "Ada L4", 24, 300, 4.82},
	{"T4", "Tesla T4", 16, 320, 1.96},
}

var models = []Model{
	{"qwen3-coder-30b", "Qwen3 Coder 30B", "qwen3-coder:30b", "Qwen/Qwen3-Coder-30B-A3B-Instruct", "Fastest coding MoE", 18, 24, 64, 0, "builtin"},
	{"llama-3.3-70b", "Llama 3.3 70B", "llama3.3:70b", "unsloth/Llama-3.3-70B-Instruct-GGUF", "Heavy reasoning", 42, 80, 64, 0, "builtin"},
	{"deepseek-r1-32b", "DeepSeek R1 32B", "deepseek-r1:32b", "deepseek-ai/DeepSeek-R1-Distill-Qwen-32B", "Logic and debugging", 20, 24, 32, 0, "builtin"},
	{"qwen2.5-coder-32b", "Qwen2.5 Coder 32B", "qwen2.5-coder:32b", "Qwen/Qwen2.5-Coder-32B-Instruct", "Strong coding", 20, 24, 32, 0, "builtin"},
	{"gemma-3-27b", "Gemma 3 27B", "gemma3:27b", "google/gemma-3-27b-it", "General tasks", 17, 24, 64, 0, "builtin"},
	{"qwen2.5-coder-14b", "Qwen2.5 Coder 14B", "qwen2.5-coder:14b", "Qwen/Qwen2.5-Coder-14B-Instruct", "Fast cheap coding", 9, 16, 32, 0, "builtin"},
	{"gemma-3-12b", "Gemma 3 12B", "gemma3:12b", "google/gemma-3-12b-it", "Lightweight chat", 8, 16, 32, 0, "builtin"},
}

// DescribePlan maps raw API subscription tiers into user-facing plan names.
func DescribePlan(tier string) string {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case "PRO_PLUS":
		return "Google AI Ultra / Colab Pro+"
	case "PRO":
		return "Google AI Pro / Colab Pro"
	case "FREE":
		return "Colab Free"
	case "SIMULATED":
		return "Preview (offline)"
	default:
		return "Google AI Plan"
	}
}

// PlanAllowanceCU returns approximate monthly Colab Compute Units by tier.
func PlanAllowanceCU(tier string) int {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case "PRO_PLUS":
		return 500
	case "PRO":
		return 100
	default:
		return 0
	}
}

func GPUs() []GPU     { return append([]GPU(nil), gpus...) }
func Models() []Model { return append([]Model(nil), models...) }

func LookupGPU(code string) (GPU, bool) {
	u := strings.ToUpper(strings.TrimSpace(code))
	for _, g := range gpus {
		if g.Code == u {
			return g, true
		}
	}
	return GPU{}, false
}

func LookupModel(id string) (Model, bool) {
	low := strings.ToLower(strings.TrimSpace(id))
	for _, m := range models {
		if strings.ToLower(m.ID) == low {
			return m, true
		}
	}
	return Model{}, false
}

func ParseGPUList(csv string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, p := range strings.Split(csv, ",") {
		if u := strings.ToUpper(strings.TrimSpace(p)); u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}
