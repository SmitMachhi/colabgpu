// Package hf fetches live LLM GGUF models directly from Hugging Face without caching.
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

const DefaultAPIURL = "https://huggingface.co/api/models"

type apiSibling struct {
	RFilename string `json:"rfilename"`
	Size      int64  `json:"size"`
}

type apiModel struct {
	ID          string `json:"id"`
	PipelineTag string `json:"pipeline_tag"`
	Gated       any    `json:"gated"`
	Downloads   int    `json:"downloads"`
	Likes       int    `json:"likes"`
	GGUF        *struct {
		Total int64 `json:"total"`
	} `json:"gguf"`
	Siblings []apiSibling `json:"siblings"`
}

// SearchCategory queries a live Hugging Face category, family fork list, or explicit search.
func SearchCategory(ctx context.Context, client *http.Client, apiURL, categoryID, query string, eligible []string, bench map[string]float64, limit int) ([]catalog.ModelFit, error) {
	items, apiURL, client, limit, err := fetchCategoryItems(ctx, client, apiURL, categoryID, query, eligible, limit)
	if err != nil {
		return nil, err
	}
	mode := resolveFilterMode(categoryID, query)
	fits := filterLLMs(items, eligible, bench, limit, mode)
	enrichQ4Sizes(ctx, client, apiURL, fits)
	return fits, nil
}

// FetchTrendingWithFamilies fetches live trending GGUFs, discovers top model families, and dedupes Trending.
func FetchTrendingWithFamilies(ctx context.Context, client *http.Client, apiURL string, eligible []string, bench map[string]float64, limit, maxFamilies int) ([]catalog.ModelFit, []Category, error) {
	items, apiURL, client, limit, err := fetchCategoryItems(ctx, client, apiURL, "trending", "", eligible, limit)
	if err != nil {
		return nil, nil, err
	}
	families := extractTrendingFamilies(items, maxFamilies)
	fits := filterLLMs(items, eligible, bench, limit, "trending")
	enrichQ4Sizes(ctx, client, apiURL, fits)
	return fits, families, nil
}

func fetchCategoryItems(ctx context.Context, client *http.Client, apiURL, categoryID, query string, eligible []string, limit int) ([]apiModel, string, *http.Client, int, error) {
	apiURL, client, limit = normalizeArgs(apiURL, client, limit)
	raw, err := getJSON(ctx, client, categoryQueryURL(apiURL, categoryID, query))
	if err != nil {
		return nil, "", nil, 0, err
	}
	var items []apiModel
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, "", nil, 0, fmt.Errorf("decode huggingface response: %w", err)
	}
	if eligibleHasG4(eligible) || strings.Contains(strings.ToLower(query), "ninfer") {
		if nURL := ninferQueryURL(apiURL, categoryID, query); nURL != "" {
			capTrending := 0
			if categoryID == "trending" && strings.TrimSpace(query) == "" {
				capTrending = 3
			}
			items = mergeNinferItems(ctx, client, nURL, items, capTrending)
		}
	}
	return items, apiURL, client, limit, nil
}

func mergeNinferItems(ctx context.Context, client *http.Client, nURL string, items []apiModel, maxAdd int) []apiModel {
	raw, err := getJSON(ctx, client, nURL)
	if err != nil {
		return items
	}
	var nItems []apiModel
	if json.Unmarshal(raw, &nItems) != nil || len(nItems) == 0 {
		return items
	}
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		seen[it.ID] = true
	}
	var merged []apiModel
	for _, it := range nItems {
		if !isNinferID(it.ID) || seen[it.ID] || isAdapterOrEmpty(it) {
			continue
		}
		if maxAdd > 0 && isBrowseNoise(it) {
			continue
		}
		seen[it.ID] = true
		merged = append(merged, it)
		if maxAdd > 0 && len(merged) >= maxAdd {
			break
		}
	}
	return append(merged, items...)
}

func resolveFilterMode(categoryID, query string) string {
	if strings.TrimSpace(query) != "" {
		return "search"
	}
	if strings.HasPrefix(strings.TrimSpace(categoryID), "family:") {
		return "family"
	}
	return "trending"
}

func filterLLMs(items []apiModel, eligible []string, bench map[string]float64, limit int, mode string) []catalog.ModelFit {
	gpu := ""
	if len(eligible) > 0 {
		gpu = eligible[0]
	}
	nonBlackwell := !hasBlackwell(eligible)
	seen := make(map[string]bool)
	var out []catalog.ModelFit
	for _, it := range items {
		if !isLLM(it) {
			continue
		}
		m := toCatalogModel(it)
		if nonBlackwell && mode != "search" && m.IsNinfer {
			continue
		}
		if mode == "trending" {
			k := dedupeKey(it.ID)
			if isBrowseNoise(it) || seen[k] {
				continue
			}
			seen[k] = true
		} else if mode == "family" && isAdapterOrEmpty(it) {
			continue
		}
		out = append(out, catalog.ModelFit{Model: m, BestGPU: gpu, MeasuredTPS: bench[it.ID+"@"+gpu]})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func isLLM(it apiModel) bool {
	tag := strings.ToLower(strings.TrimSpace(it.PipelineTag))
	if tag == "text-generation" || tag == "image-text-to-text" {
		return true
	}
	if tag != "" || (!isNinferID(it.ID) && (it.GGUF == nil || it.GGUF.Total < 500_000_000)) {
		return false
	}
	low := strings.ToLower(it.ID)
	for _, bad := range []string{"audio", "asr", "whisper", "parakeet", "tts", "speech", "embed", "rerank"} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	return true
}

func isGated(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		t := strings.TrimSpace(strings.ToLower(x))
		return t != "" && t != "false"
	default:
		return false
	}
}

func toCatalogModel(it apiModel) catalog.Model {
	var params int64
	if it.GGUF != nil {
		params = it.GGUF.Total
	}
	return catalog.Model{
		ID: it.ID, HFRepo: it.ID, Gated: isGated(it.Gated),
		IsNinfer: isNinferID(it.ID), PipelineTag: it.PipelineTag, Params: params,
		Downloads: it.Downloads, Likes: it.Likes,
	}
}
