package hf

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchModelsAndCache(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Query().Get("pipeline_tag") != "text-generation" {
			t.Errorf("unexpected pipeline_tag: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`[
			{"id":"prism-ml/Ternary-Bonsai-2.5-27B-GGUF","downloads":962541,"trendingScore":573,"gguf":{"total":26895998464,"context_length":262144,"totalFileSize":8975863424}},
			{"id":"openbmb/MiniCPM5-15B-A2.5B","downloads":15,"trendingScore":116,"safetensors":{"parameters":{"BF16":15002552320},"total":15002556640}}
		]`))
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "hf-cache.json")
	models, err := FetchModels(context.Background(), srv.Client(), srv.URL, "", cachePath, 10)
	if err != nil {
		t.Fatalf("FetchModels err: %v", err)
	}
	if len(models) != 2 || hits != 1 {
		t.Fatalf("got len=%d hits=%d, want 2 and 1", len(models), hits)
	}

	cached, err := FetchModels(context.Background(), srv.Client(), srv.URL, "", cachePath, 10)
	if err != nil || len(cached) != 2 || hits != 1 {
		t.Fatalf("expected cache hit with hits==1, got len=%d hits=%d err=%v", len(cached), hits, err)
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	if _, err := FetchModels(context.Background(), errSrv.Client(), errSrv.URL, "qwen", "", 10); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error, got %v", err)
	}
}

func TestMatchHardware(t *testing.T) {
	models := []Model{
		{ID: "Amazon-FMR/Ergo", TrendingScore: 1601, Safetensors: &SafetensorsInfo{Parameters: map[string]int64{"U8": 1082331758592}, Total: 1105550933760}},
		{ID: "mlx-community/Qwen-7B-4bit", TrendingScore: 999, Safetensors: &SafetensorsInfo{Total: 7000000000}},
		{ID: "prism-ml/Ternary-Bonsai-2.5-27B-GGUF", Downloads: 962541, TrendingScore: 573, GGUF: &GGUFInfo{Total: 26895998464, ContextLength: 262144, TotalFileSize: 8975863424}},
		{ID: "openbmb/MiniCPM5-15B-A2.5B", Downloads: 15, TrendingScore: 116, Safetensors: &SafetensorsInfo{Parameters: map[string]int64{"BF16": 15002552320}, Total: 15002556640}},
		{ID: "unsloth/DeepSeek-V3-MoE-180B", TrendingScore: 200, Tags: []string{"moe"}, Safetensors: &SafetensorsInfo{Total: 180000000000}},
	}

	t4 := MatchHardware(models, []string{"T4"}, 10)
	for _, m := range t4 {
		if strings.Contains(m.ID, "Ergo") || strings.Contains(m.ID, "mlx") {
			t.Fatalf("T4 should not include Ergo or MLX: %+v", m)
		}
	}
	if len(t4) != 2 {
		t.Fatalf("expected 2 T4 matches (27B ternary GGUF 9GB + 15B Q4 est 8.7GB), got %+v", t4)
	}

	g4 := MatchHardware(models, []string{"T4", "G4"}, 10)
	foundMoE := false
	for _, m := range g4 {
		if m.ID == "unsloth/DeepSeek-V3-MoE-180B" && m.FitKind == "VRAM+RAM" && m.BestGPU.Code == "G4" {
			foundMoE = true
		}
	}
	if !foundMoE {
		t.Fatalf("expected MoE tiered VRAM+RAM match on G4, got %+v", g4)
	}
}
