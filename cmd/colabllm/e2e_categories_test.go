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
	"testing/iotest"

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
	if k, _ := tui.DecodeInput([]byte("\x1b[C")); k != tui.KeyRight {
		t.Fatalf("Right decode = %v, want KeyRight", k)
	}
	var out, outPos bytes.Buffer
	sum := tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: []string{"L4"}, Categories: categoryLabels(), ActiveCategory: 0}
	tui.RenderStepModel(&out, sum, fits, "", "", 0)
	tui.RenderStepModel(&outPos, sum, fits, "", "", 1)
	txt := out.String()
	for _, want := range []string{"[Enter Manually]", "\x1b[1;30;46m Trending \x1b[0m", "Coding", "Reasoning", "Vision", "Chat", "(7 models)", "────"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("Step 2 missing %q:\n%s", want, txt)
		}
	}
	if !strings.Contains(outPos.String(), "(1/7)") || strings.Contains(txt, "> _") || strings.Contains(txt, fits[6].Model.ID) || strings.Contains(txt, "\x1b[2J") {
		t.Fatalf("Step 2 must cap 5 visible rows, show (1/7), & avoid floating cursor / ESC[2J:\n%s", txt)
	}
}

func TestE2EManualGGUFScreenAndURLParse(t *testing.T) {
	if got := hf.NormalizeRepoInput("https://huggingface.co/unsloth/Qwen3.8-27B-GGUF/blob/main/Qwen3.8-27B-Q4_K_M.gguf?download=true"); got != "unsloth/Qwen3.8-27B-GGUF:Qwen3.8-27B-Q4_K_M.gguf" {
		t.Fatalf("blob URL normalize = %q", got)
	}
	if got := hf.NormalizeRepoInput("https://huggingface.co/org/m/resolve/main/m-Q4_K_M-00001-of-00003.gguf"); got != "org/m:m-Q4_K_M" {
		t.Fatalf("sharded resolve URL normalize = %q", got)
	}
	sum := tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: []string{"L4"}}
	var emptyOut, urlOut, kwOut bytes.Buffer
	tui.RenderManualGGUF(&emptyOut, sum, "", "")
	tui.RenderManualGGUF(&urlOut, sum, "https://huggingface.co/unsloth/Qwen3.8-27B-GGUF/blob/main/Q4_K_M.gguf", "")
	tui.RenderManualGGUF(&kwOut, sum, "deepseek", "")
	if !strings.Contains(emptyOut.String(), "Paste GGUF model") || !strings.Contains(emptyOut.String(), "Accepted formats:") {
		t.Fatalf("empty manual screen missing header/guide:\n%s", emptyOut.String())
	}
	if !strings.Contains(urlOut.String(), "Repo:  unsloth/Qwen3.8-27B-GGUF") || !strings.Contains(urlOut.String(), "Quant: Q4_K_M.gguf") || strings.Contains(urlOut.String(), "\x1b[2J") {
		t.Fatalf("manual URL preview broken:\n%s", urlOut.String())
	}
	if !strings.Contains(kwOut.String(), "Will search Hugging Face") {
		t.Fatalf("manual keyword preview broken:\n%s", kwOut.String())
	}
	sum = tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: []string{"L4"}, Categories: categoryLabels(), ActiveCategory: 1}
	var loadOut bytes.Buffer
	tui.RenderStepModelLoading(&loadOut, sum, 2)
	if !strings.Contains(loadOut.String(), "\x1b[1;30;46m Coding \x1b[0m") || !strings.Contains(loadOut.String(), "loading...") || !strings.Contains(loadOut.String(), "░") || strings.Contains(loadOut.String(), "\x1b[2J") {
		t.Fatalf("in-place shimmer screen broken:\n%s", loadOut.String())
	}
	var sink bytes.Buffer
	if p, err := tui.PickModel(strings.NewReader("\x1b[C"), &sink, sum, nil, "", ""); err != nil || p.CatDelta != 1 {
		t.Fatalf("Right arrow on Step 2 = (%+v, %v), want CatDelta=1", p, err)
	}
	if p, err := tui.PickModel(strings.NewReader("\r"), &sink, sum, nil, "", ""); err != nil || !p.OpenManual {
		t.Fatalf("Enter on row 0 = (%+v, %v), want OpenManual", p, err)
	}
	if p, err := tui.PickModel(strings.NewReader("unsloth"), &sink, sum, nil, "", ""); err != nil || !p.OpenManual || p.ManualSeed != "unsloth" {
		t.Fatalf("typing on Step 2 = (%+v, %v), want OpenManual+seed", p, err)
	}
	if got, back, quit := tui.PromptManualGGUF(iotest.OneByteReader(strings.NewReader("bad\x15org/repo\r")), &sink, sum, "", ""); got != "org/repo" || back || quit {
		t.Fatalf("PromptManualGGUF Ctrl+U+Enter = (%q, back=%v, quit=%v)", got, back, quit)
	}
	if _, back, quit := tui.PromptManualGGUF(strings.NewReader("\x1b"), &sink, sum, "", ""); !back || quit {
		t.Fatalf("PromptManualGGUF Esc = (back=%v, quit=%v)", back, quit)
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
