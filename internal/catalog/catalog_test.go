package catalog

import (
	"path/filepath"
	"testing"
)

func TestDescribePlanAndMatchModels(t *testing.T) {
	if got := DescribePlan("PRO_PLUS"); got != "Google AI Ultra / Colab Pro+" {
		t.Fatalf("DescribePlan(PRO_PLUS) = %q", got)
	}
	bench := map[string]float64{"qwen2.5-coder-14b@T4": 77}
	fitsT4 := MatchModels([]string{"T4"}, bench)
	if len(fitsT4) != 2 || !fitsT4[0].Measured || fitsT4[0].EstTPS != 77 {
		t.Fatalf("unexpected T4 fits: %+v", fitsT4)
	}
	fitsG4 := MatchModels([]string{"T4", "L4", "G4"}, nil)
	if len(fitsG4) < 6 || fitsG4[0].BestGPU.Code != "G4" {
		t.Fatalf("unexpected G4 fits: %+v", fitsG4)
	}
}

func TestRouteGPUAndBenchPersistence(t *testing.T) {
	elig := []string{"G4", "H100", "A100", "L4", "T4"}
	if got, err := RouteGPU("cheap", elig, 24); err != nil || got != "L4" {
		t.Fatalf("RouteGPU(cheap, 24) = (%q, %v), want L4", got, err)
	}
	if got, err := RouteGPU("smart", elig, 24); err != nil || got != "H100" {
		t.Fatalf("RouteGPU(smart, 24) = (%q, %v), want H100", got, err)
	}
	if _, err := RouteGPU("bogus", elig, 16); err == nil {
		t.Fatal("expected error for bogus GPU mode")
	}
	p := filepath.Join(t.TempDir(), "bench.json")
	SaveBench(p, "qwen3-coder-30b", "G4", 112.4)
	if got := LoadBench(p)["qwen3-coder-30b@G4"]; got != 112.4 {
		t.Fatalf("LoadBench = %v, want 112.4", got)
	}
	if PlanAllowanceCU("PRO_PLUS") != 500 || PlanAllowanceCU("PRO") != 100 || PlanAllowanceCU("FREE") != 0 {
		t.Fatalf("unexpected PlanAllowanceCU values")
	}
	fit24 := FittingGPUs(24, elig)
	if len(fit24) != 4 || fit24[0].Code != "G4" || fit24[1].Code != "H100" || fit24[3].Code != "L4" {
		t.Fatalf("unexpected FittingGPUs(24): %+v", fit24)
	}
}
