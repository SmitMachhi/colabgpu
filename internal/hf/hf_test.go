package hf

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchGGUFAndFit(t *testing.T) {
	hits := 0
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotQuery = r.URL.RawQuery
		_, _ = io.WriteString(w, `[
			{"id":"org/Tiny-Embed-GGUF","downloads":5000,"gguf":{"total":500000000}},
			{"id":"org/Giant-405B-GGUF","downloads":500,"gguf":{"total":405000000000}},
			{"id":"org/Qwen3-30B-GGUF","downloads":1200,"gguf":{"total":30000000000}},
			{"id":"org/Qwen3-14B-GGUF","downloads":900,"gguf":{"total":14000000000}},
			{"id":"org/Coder-7B-GGUF","downloads":800}
		]`)
	}))
	defer srv.Close()

	cache := filepath.Join(t.TempDir(), "hf_cache.json")
	fits, err := SearchGGUF(context.Background(), srv.Client(), srv.URL, "", []string{"T4", "L4", "H100"}, cache, 5)
	if err != nil {
		t.Fatalf("SearchGGUF err: %v", err)
	}
	if !strings.Contains(gotQuery, "filter=gguf,text-generation") || !strings.Contains(gotQuery, "expand[]=gguf") {
		t.Fatalf("missing required HF params: %s", gotQuery)
	}
	if len(fits) != 3 || fits[0].Model.ID != "org/Qwen3-30B-GGUF" || fits[0].BestGPU.Code != "L4" || fits[1].BestGPU.Code != "T4" {
		t.Fatalf("unexpected fits: %+v", fits)
	}
	if fits[0].Model.Downloads != 1200 || fits[0].Model.Source != "hf" {
		t.Fatalf("expected Downloads=1200 & Source=hf, got %+v", fits[0].Model)
	}

	// Empty query should hit fresh cache rather than HTTP server.
	if _, err := SearchGGUF(context.Background(), srv.Client(), srv.URL, "", []string{"T4", "L4"}, cache, 5); err != nil {
		t.Fatalf("cached SearchGGUF err: %v", err)
	}
	if hits != 1 {
		t.Fatalf("expected 1 HTTP hit due to 30m cache, got %d", hits)
	}
}
