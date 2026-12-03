package catalog

import (
	"math"
	"testing"
)

func matchIDs(matches []ModelMatch) map[string]ModelMatch {
	out := make(map[string]ModelMatch, len(matches))
	for _, m := range matches {
		out[m.Model.ID] = m
	}
	return out
}

func TestMatchModelsByGPUTier(t *testing.T) {
	t4 := matchIDs(MatchModels([]string{"T4"}))
	if !hasKey(t4, "qwen2.5-coder-14b-q4") || !hasKey(t4, "gemma-3-12b-q4") {
		t.Fatalf("T4 missing expected 12B-14B models: %+v", t4)
	}
	if hasKey(t4, "qwen2.5-coder-32b-q4") || hasKey(t4, "glm-5.3-flash-2.51bpw") {
		t.Fatalf("T4 should not match >=32B models: %+v", t4)
	}

	l4 := matchIDs(MatchModels([]string{"L4"}))
	if !hasKey(l4, "qwen2.5-coder-32b-q4") || !hasKey(l4, "deepseek-r1-distill-32b-q4") {
		t.Fatalf("L4 missing expected 32B models: %+v", l4)
	}
	if hasKey(l4, "llama-3.3-70b-q4") {
		t.Fatalf("L4 should not match 70B models: %+v", l4)
	}

	a100 := matchIDs(MatchModels([]string{"A100"}))
	if !hasKey(a100, "llama-3.3-70b-q4") || !hasKey(a100, "qwen3-coder-70b-q4") {
		t.Fatalf("A100 missing expected 70B models: %+v", a100)
	}
	if hasKey(a100, "glm-5.3-flash-2.51bpw") {
		t.Fatalf("A100 (80GB) should not match GLM-5.3-Flash (96GB min VRAM): %+v", a100)
	}

	all := matchIDs(MatchModels([]string{"T4", "L4", "A100", "H100", "G4"}))
	glm, ok := all["glm-5.3-flash-2.51bpw"]
	if !ok {
		t.Fatalf("G4 tier missing glm-5.3-flash-2.51bpw")
	}
	if glm.BestGPU.Code != "G4" {
		t.Fatalf("glm-5.3-flash-2.51bpw BestGPU = %s, want G4", glm.BestGPU.Code)
	}
	if got := all["llama-3.3-70b-q4"].BestGPU.Code; got != "G4" {
		t.Fatalf("llama-3.3-70b-q4 BestGPU = %s, want G4 (lowest CU/hr)", got)
	}

	if empty := MatchModels(nil); len(empty) != 0 {
		t.Fatalf("empty GPU list returned %d matches, want 0", len(empty))
	}
}

func TestHoursRemaining(t *testing.T) {
	got := HoursRemaining(200, 10.05)
	if math.Abs(got-19.9004975) > 0.01 {
		t.Fatalf("HoursRemaining(200, 10.05) = %v, want ~19.9", got)
	}
	if z := HoursRemaining(0, 10.05); z != 0 {
		t.Fatalf("HoursRemaining(0, 10.05) = %v, want 0", z)
	}
	if z := HoursRemaining(200, 0); z != 0 {
		t.Fatalf("HoursRemaining(200, 0) = %v, want 0", z)
	}
}

func TestDescribePlan(t *testing.T) {
	for _, tc := range []struct {
		tier    string
		balance float64
		want    string
	}{
		{"FREE", 0, "Colab Free"},
		{"SIMULATED", 200, "Preview"},
		{"PRO", 200, "Google AI Pro"},
		{"PRO_PLUS", 1000, "AI Ultra 5x"},
		{"PRO_PLUS", 2000, "AI Ultra 20x"},
	} {
		if got := DescribePlan(tc.tier, tc.balance).Name; got != tc.want {
			t.Fatalf("DescribePlan(%q, %.0f) = %q, want %q", tc.tier, tc.balance, got, tc.want)
		}
	}
}

func hasKey(m map[string]ModelMatch, key string) bool {
	_, ok := m[key]
	return ok
}

func TestLookupModel(t *testing.T) {
	m, ok := LookupModel("  QWEN3-CODER-70B-Q4 ")
	if !ok || m.HFRepo != "Qwen/Qwen3-Coder-70B-Instruct" {
		t.Fatalf("LookupModel got (%+v, %v)", m, ok)
	}
	if _, ok := LookupModel("does-not-exist"); ok {
		t.Fatal("expected LookupModel to return false for unknown ID")
	}
}

func TestEstimateTPS(t *testing.T) {
	t4, _ := LookupGPU("T4")
	g4, _ := LookupGPU("G4")
	a100, _ := LookupGPU("A100")
	h100, _ := LookupGPU("H100")

	if got := EstimateTPS(t4, 9, "GPU"); got != 24 {
		t.Fatalf("EstimateTPS(T4, 9GB, GPU) = %d, want 24", got)
	}
	if got := EstimateTPS(g4, 20, "GPU"); got != 61 {
		t.Fatalf("EstimateTPS(G4, 20GB, GPU) = %d, want 61", got)
	}
	if got := EstimateTPS(a100, 42, "GPU"); got != 33 {
		t.Fatalf("EstimateTPS(A100, 42GB, GPU) = %d, want 33", got)
	}
	if got := EstimateTPS(h100, 42, "GPU"); got != 54 {
		t.Fatalf("EstimateTPS(H100, 42GB, GPU) = %d, want 54", got)
	}
	if got := EstimateTPS(g4, 100, "GPU+RAM"); got != 5 {
		t.Fatalf("EstimateTPS(G4, 100GB, GPU+RAM) = %d, want 5", got)
	}
}
