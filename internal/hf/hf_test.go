package hf

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchGGUFLiveParamsAndBench(t *testing.T) {
	hits := 0
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotQuery = r.URL.RawQuery
		_, _ = io.WriteString(w, `[
			{"id":"org/Qwen3-30B-GGUF","downloads":1200000,"likes":450,"gguf":{"total":30532122624}},
			{"id":"org/Coder-7B-GGUF","downloads":80000,"likes":90,"gguf":{"total":7600000000}}
		]`)
	}))
	defer srv.Close()

	bench := map[string]float64{"org/Qwen3-30B-GGUF@G4": 98.5}
	fits, err := SearchGGUF(context.Background(), srv.Client(), srv.URL, "qwen", []string{"G4", "T4"}, bench, 2)
	if err != nil {
		t.Fatalf("SearchGGUF err: %v", err)
	}
	if !strings.Contains(gotQuery, "filter=gguf,text-generation") || !strings.Contains(gotQuery, "expand[]=gguf") || !strings.Contains(gotQuery, "search=qwen") {
		t.Fatalf("missing required live HF params: %s", gotQuery)
	}
	if len(fits) != 2 || fits[0].Model.ID != "org/Qwen3-30B-GGUF" || fits[0].Model.Params != 30532122624 ||
		fits[0].Model.Downloads != 1200000 || fits[0].Model.Likes != 450 ||
		fits[0].BestGPU != "G4" || fits[0].MeasuredTPS != 98.5 || fits[1].MeasuredTPS != 0 {
		t.Fatalf("unexpected live fits: %+v", fits)
	}

	// Verify no disk cache short-circuits repeated calls.
	if _, err := SearchGGUF(context.Background(), srv.Client(), srv.URL, "", []string{"G4"}, nil, 2); err != nil {
		t.Fatalf("second SearchGGUF err: %v", err)
	}
	if hits != 2 {
		t.Fatalf("expected 2 live HTTP hits, got %d", hits)
	}
}
