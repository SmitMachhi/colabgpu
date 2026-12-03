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
		switch r.URL.Query().Get("filter") {
		case "gguf":
			_, _ = w.Write([]byte(`[{"id":"prism-ml/Ternary-Bonsai-2.5-27B-GGUF","downloads":962541,"trendingScore":573,"gguf":{"total":26895998464,"context_length":262144,"totalFileSize":8975863424}}]`))
		case "safetensors":
			_, _ = w.Write([]byte(`[
				{"id":"prism-ml/Ternary-Bonsai-2.5-27B-GGUF","downloads":962541},
				{"id":"openbmb/MiniCPM5-15B-A2.5B","downloads":15,"trendingScore":116,"safetensors":{"parameters":{"BF16":15002552320},"total":15002556640}}
			]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "hf-cache.json")
	models, err := FetchModels(context.Background(), srv.Client(), srv.URL, "", cachePath, 10)
	if err != nil {
		t.Fatalf("FetchModels err: %v", err)
	}
	if len(models) != 2 || hits != 2 {
		t.Fatalf("got len=%d hits=%d, want 2 merged models and 2 slice calls", len(models), hits)
	}

	cached, err := FetchModels(context.Background(), srv.Client(), srv.URL, "", cachePath, 10)
	if err != nil || len(cached) != 2 || hits != 2 {
		t.Fatalf("expected cache hit with hits==2, got len=%d hits=%d err=%v", len(cached), hits, err)
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	if _, err := FetchModels(context.Background(), errSrv.Client(), errSrv.URL, "qwen", "", 10); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error, got %v", err)
	}
}

func TestMatchHardwareBestToWorstAndTPS(t *testing.T) {
	models := []Model{
		{ID: "Amazon-FMR/Ergo", TrendingScore: 1601, Safetensors: &SafetensorsInfo{Parameters: map[string]int64{"U8": 1082331758592}, Total: 1105550933760}},
		{ID: "mlx-community/Qwen-7B-4bit", TrendingScore: 999, Safetensors: &SafetensorsInfo{Total: 7000000000}},
		{ID: "Tiny/1B-Chat-GGUF", Downloads: 999999, GGUF: &GGUFInfo{Total: 1000000000}},
		{ID: "unsloth/Qwen2.5-3B-Instruct-GGUF", Downloads: 5000, TrendingScore: 50, GGUF: &GGUFInfo{Total: 3000000000}},
		{ID: "Qwen/Qwen3-32B-Instruct-GGUF", Downloads: 50000, TrendingScore: 150, GGUF: &GGUFInfo{Total: 32000000000, ContextLength: 65536}},
		{ID: "unsloth/Qwen3-14B-FP4", Downloads: 500, TrendingScore: 220, Safetensors: &SafetensorsInfo{Parameters: map[string]int64{"F4": 14000000000}, Total: 14000000000}},
		{ID: "unsloth/DeepSeek-V3-MoE-180B-GGUF", TrendingScore: 200, Tags: []string{"moe"}, GGUF: &GGUFInfo{Total: 180000000000, ContextLength: 65536}},
	}

	ranked := MatchHardware(models, []string{"T4", "L4", "G4"}, 10)
	if len(ranked) != 4 {
		t.Fatalf("expected 4 ranked matches (>=2B, excl Ergo/MLX), got %+v", ranked)
	}
	if ranked[0].ID != "Qwen/Qwen3-32B-Instruct-GGUF" {
		t.Fatalf("expected Qwen3-32B-Instruct-GGUF ranked #1, got %+v", ranked)
	}
	if ranked[0].BestGPU.Code != "G4" || ranked[0].EstTPS < 50 {
		t.Fatalf("expected 32B to pick G4 (>=25 tok/s) over L4, got gpu=%s tps=%d", ranked[0].BestGPU.Code, ranked[0].EstTPS)
	}
	if ranked[len(ranked)-1].FitKind != "GPU+RAM" {
		t.Fatalf("expected GPU+RAM MoE model ranked last, got %+v", ranked[len(ranked)-1])
	}
}
