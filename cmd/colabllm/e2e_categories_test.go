package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

func TestE2ECategoryBrowseDedupeAndScroll(t *testing.T) {
	var mu sync.Mutex
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			mu.Lock()
			queries = append(queries, r.URL.Query())
			mu.Unlock()
			_, _ = io.WriteString(w, mockCategoryCatalogJSON())
			return
		}
		if strings.HasPrefix(r.URL.Path, "/models/") {
			repo := strings.TrimPrefix(r.URL.Path, "/models/")
			_, _ = io.WriteString(w, `{"id":"`+repo+`","siblings":[{"rfilename":"m-Q4_K_M.gguf","size":14000000000}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	fits, err := hf.SearchCategory(context.Background(), srv.Client(), srv.URL+"/models", "trending", "", []string{"L4"}, nil, 15)
	if err != nil {
		t.Fatalf("SearchCategory trending: %v", err)
	}
	if len(fits) != 7 {
		t.Fatalf("want 7 deduped clean models, got %d (%+v)", len(fits), fits)
	}
	for _, cat := range []string{"coding", "reasoning", "vision", "chat"} {
		if _, err := hf.SearchCategory(context.Background(), srv.Client(), srv.URL+"/models", cat, "", nil, nil, 5); err != nil {
			t.Fatalf("SearchCategory %s: %v", cat, err)
		}
	}
	unc, err := hf.SearchCategory(context.Background(), srv.Client(), srv.URL+"/models", "trending", "uncensored", nil, nil, 15)
	if err != nil || len(unc) == 0 || !strings.Contains(strings.ToLower(unc[0].Model.ID), "uncensored") {
		t.Fatalf("explicit search should include uncensored: got %+v, err=%v", unc, err)
	}
	assertCategoryQueries(t, &mu, queries)

	if k, _ := tui.DecodeInput([]byte("\t")); k != tui.KeyTab {
		t.Fatalf("Tab decode = %v, want KeyTab", k)
	}
	if k, _ := tui.DecodeInput([]byte("\x1b[Z")); k != tui.KeyShiftTab {
		t.Fatalf("Shift+Tab decode = %v, want KeyShiftTab", k)
	}
	var out bytes.Buffer
	sum := tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: []string{"L4"}, Categories: categoryLabels(), ActiveCategory: 0}
	tui.RenderStepModel(&out, sum, fits, "", "", 0)
	txt := out.String()
	for _, want := range []string{"[Trending]", "Coding", "Reasoning", "Vision", "Chat", "(1/7)"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("Step 2 missing %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, fits[6].Model.ID) || strings.Contains(txt, "\x1b[2J") {
		t.Fatalf("Step 2 must cap 5 visible rows & avoid ESC[2J:\n%s", txt)
	}
}

func assertCategoryQueries(t *testing.T, mu *sync.Mutex, queries []url.Values) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	if len(queries) < 6 {
		t.Fatalf("expected 6 category/search calls, got %d", len(queries))
	}
	if queries[0].Get("sort") != "trendingScore" {
		t.Fatalf("trending sort = %q, want trendingScore", queries[0].Get("sort"))
	}
	if queries[1].Get("filter") != "gguf,code" || queries[2].Get("filter") != "gguf,reasoning" {
		t.Fatalf("bad coding/reasoning filters: %v / %v", queries[1], queries[2])
	}
	if queries[3].Get("pipeline_tag") != "image-text-to-text" || queries[4].Get("pipeline_tag") != "text-generation" {
		t.Fatalf("bad vision/chat pipeline tags: %v / %v", queries[3], queries[4])
	}
}

func mockCategoryCatalogJSON() string {
	return `[
		{"id":"org/Uncensored-Test-GGUF","pipeline_tag":"text-generation","downloads":999},
		{"id":"org/Zero-DL-GGUF","pipeline_tag":"text-generation","downloads":0},
		{"id":"unsloth/Model-A-GGUF","pipeline_tag":"text-generation","downloads":500},
		{"id":"mirror/Model-A-Strata","pipeline_tag":"text-generation","downloads":400},
		{"id":"org/Model-B-GGUF","pipeline_tag":"text-generation","downloads":350},
		{"id":"org/Model-C-GGUF","pipeline_tag":"text-generation","downloads":300},
		{"id":"org/Model-D-GGUF","pipeline_tag":"text-generation","downloads":250},
		{"id":"org/Model-E-GGUF","pipeline_tag":"text-generation","downloads":200},
		{"id":"org/Model-F-GGUF","pipeline_tag":"text-generation","downloads":150},
		{"id":"org/Model-G-GGUF","pipeline_tag":"text-generation","downloads":100}
	]`
}
