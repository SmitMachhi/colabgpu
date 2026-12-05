package catalog

import (
	"path/filepath"
	"testing"
)

func TestRouteGPUFitGradeAndBenchPersistence(t *testing.T) {
	elig := []string{"A100", "G4", "T4"}
	if got, err := RouteGPU("auto", elig); err != nil || got != "A100" {
		t.Fatalf("RouteGPU(auto) = (%q, %v), want A100", got, err)
	}
	if got, err := RouteGPU("g4", elig); err != nil || got != "G4" {
		t.Fatalf("RouteGPU(g4) = (%q, %v), want G4", got, err)
	}
	if _, err := RouteGPU("H100", elig); err == nil {
		t.Fatal("expected error when GPU is not in live eligible list")
	}
	if _, err := RouteGPU("auto", nil); err == nil {
		t.Fatal("expected error when eligible list is empty")
	}

	m27 := Model{Params: 27_300_000_000}
	if g, _ := FitGrade(m27, "A100"); g != "good" {
		t.Fatalf("27B on A100 = %q, want good", g)
	}
	if g, _ := FitGrade(m27, "T4"); g != "ok" {
		t.Fatalf("27B on T4 = %q, want ok", g)
	}
	if g, _ := FitGrade(Model{Q4Bytes: 137_000_000_000}, "T4"); g != "bad" {
		t.Fatalf("137GB on T4 = %q, want bad", g)
	}

	p := filepath.Join(t.TempDir(), "bench.json")
	SaveBench(p, "unsloth/Qwen3.8-27B-GGUF", "A100", 112.4)
	if got := LoadBench(p)["unsloth/Qwen3.8-27B-GGUF@A100"]; got != 112.4 {
		t.Fatalf("LoadBench = %v, want 112.4", got)
	}
}
