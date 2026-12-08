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

	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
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

	fits, fams, err := hf.FetchTrendingWithFamilies(context.Background(), srv.Client(), srv.URL+"/models", []string{"L4"}, nil, 15, 4)
	if err != nil {
		t.Fatalf("FetchTrendingWithFamilies: %v", err)
	}
	if len(fits) != 8 {
		t.Fatalf("want 8 deduped clean trending models, got %d (%+v)", len(fits), fits)
	}
	if len(fams) != 4 || fams[0].Label != "Qwen" || fams[1].Label != "DeepSeek" || fams[2].Label != "Kimi" || fams[3].Label != "Gemma" {
		t.Fatalf("unexpected extracted live families: %+v", fams)
	}
	qwenForks, err := hf.SearchCategory(context.Background(), srv.Client(), srv.URL+"/models", fams[0].ID, "", nil, nil, 15)
	if err != nil || len(qwenForks) < 3 {
		t.Fatalf("family:Qwen should list multiple forks without dedupe/uncensored blocking: got %+v, err=%v", qwenForks, err)
	}
	for _, f := range qwenForks {
		if strings.Contains(strings.ToLower(f.Model.ID), "lora") || f.Model.Downloads == 0 {
			t.Fatalf("family fork list must skip LoRA/0-DL: %+v", f)
		}
	}
	unc, err := hf.SearchCategory(context.Background(), srv.Client(), srv.URL+"/models", "trending", "uncensored", nil, nil, 15)
	if err != nil || len(unc) < 2 || !strings.Contains(strings.ToLower(unc[1].Model.ID), "uncensored") {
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
	tabs := []string{"Trending", "Qwen", "DeepSeek", "Kimi", "Gemma"}
	sum := tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: []string{"L4"}, Categories: tabs, ActiveCategory: 0}
	tui.RenderStepModel(&out, sum, fits, "", "", 0)
	tui.RenderStepModel(&outPos, sum, fits, "", "", 1)
	txt := out.String()
	for _, want := range []string{"Enter manually", "\x1b[1;4;97mTrending\x1b[0m", "Qwen", "DeepSeek", "Kimi", "Gemma", "(8 models)", "────"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("Step 2 missing %q:\n%s", want, txt)
		}
	}
	if !strings.Contains(outPos.String(), "(1/8)") || strings.Contains(txt, "> _") || strings.Contains(txt, fits[6].Model.ID) || strings.Contains(txt, "\x1b[2J") {
		t.Fatalf("Step 2 must cap 5 visible rows, show (1/8), & avoid floating cursor / ESC[2J:\n%s", txt)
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
	sum = tui.ComputeSummary{SelectedGPU: "auto", EligibleGPUs: []string{"L4"}, Categories: []string{"Trending", "Qwen", "DeepSeek", "Kimi", "Gemma"}, ActiveCategory: 1}
	var loadOut bytes.Buffer
	tui.RenderStepModelLoading(&loadOut, sum, 2)
	if !strings.Contains(loadOut.String(), "\x1b[1;4;97mQwen\x1b[0m") || !strings.Contains(loadOut.String(), "loading...") || !strings.Contains(loadOut.String(), "━") || strings.Contains(loadOut.String(), "\x1b[2J") {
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
	if len(queries) < 3 {
		t.Fatalf("expected >= 3 HF calls, got %d", len(queries))
	}
	for i, q := range queries {
		if q.Get("sort") != "trendingScore" {
			t.Fatalf("query[%d] sort = %q, want trendingScore", i, q.Get("sort"))
		}
	}
	if queries[0].Get("limit") != "100" {
		t.Fatalf("trending limit = %q, want 100", queries[0].Get("limit"))
	}
	if queries[1].Get("search") != "Qwen" || queries[2].Get("search") != "uncensored" {
		t.Fatalf("unexpected search params: q1=%v q2=%v", queries[1], queries[2])
	}
}

func mockCategoryCatalogJSON() string {
	return `[
		{"id":"unsloth/Qwen4-35B-A3B-GGUF","pipeline_tag":"text-generation","downloads":999},
		{"id":"AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF","pipeline_tag":"text-generation","downloads":888},
		{"id":"bartowski/Qwen4-35B-A3B-Strata","pipeline_tag":"text-generation","downloads":777},
		{"id":"bad/Qwen4-LoRA","pipeline_tag":"text-generation","downloads":666},
		{"id":"org/Zero-DL-GGUF","pipeline_tag":"text-generation","downloads":0},
		{"id":"mradermacher/DeepSeek-V4-GGUF","pipeline_tag":"text-generation","downloads":500},
		{"id":"bartowski/DeepSeek-V4-GGUF","pipeline_tag":"text-generation","downloads":450},
		{"id":"unsloth/Kimi-K2-GGUF","pipeline_tag":"text-generation","downloads":400},
		{"id":"bartowski/Kimi-K2-GGUF","pipeline_tag":"text-generation","downloads":350},
		{"id":"unsloth/medgemma-2-E4B-it-GGUF","pipeline_tag":"image-text-to-text","downloads":300},
		{"id":"bartowski/gemma-4-26B-it-GGUF","pipeline_tag":"text-generation","downloads":250},
		{"id":"org/Alpha-GGUF","pipeline_tag":"text-generation","downloads":200},
		{"id":"org/Beta-GGUF","pipeline_tag":"text-generation","downloads":150},
		{"id":"org/Gamma-GGUF","pipeline_tag":"text-generation","downloads":100}
	]`
}
