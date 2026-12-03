package catalog

import (
	"path/filepath"
	"testing"
)

func TestRouteGPUAndBenchPersistence(t *testing.T) {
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

	p := filepath.Join(t.TempDir(), "bench.json")
	SaveBench(p, "unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF", "G4", 112.4)
	if got := LoadBench(p)["unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF@G4"]; got != 112.4 {
		t.Fatalf("LoadBench = %v, want 112.4", got)
	}
}
