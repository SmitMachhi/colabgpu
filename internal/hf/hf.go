// Package hf fetches live LLM GGUF models directly from Hugging Face without caching.
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/pqc"
)

const DefaultAPIURL = "https://huggingface.co/api/models"

type apiModel struct {
	ID          string `json:"id"`
	PipelineTag string `json:"pipeline_tag"`
	Gated       any    `json:"gated"`
	Downloads   int    `json:"downloads"`
	Likes       int    `json:"likes"`
	GGUF        *struct {
		Total int64 `json:"total"`
	} `json:"gguf"`
	Siblings []struct {
		RFilename string `json:"rfilename"`
		Size      int64  `json:"size"`
	} `json:"siblings"`
}

// ResolveToken reads a Hugging Face token from HF_TOKEN, HUGGING_FACE_HUB_TOKEN, or ~/.cache/huggingface/token.
func ResolveToken() string {
	for _, k := range []string{"HF_TOKEN", "HUGGING_FACE_HUB_TOKEN"} {
		if t := strings.TrimSpace(os.Getenv(k)); t != "" {
			return t
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if raw, err := os.ReadFile(filepath.Join(home, ".cache", "huggingface", "token")); err == nil {
			return strings.TrimSpace(string(raw))
		}
	}
	return ""
}

// SearchGGUF queries live trending Hugging Face GGUF LLMs (or searches a query).
func SearchGGUF(ctx context.Context, client *http.Client, apiURL, query string, eligible []string, bench map[string]float64, limit int) ([]catalog.ModelFit, error) {
	return SearchCategory(ctx, client, apiURL, "trending", query, eligible, bench, limit)
}

// SearchCategory queries a live Hugging Face GGUF category, deduplicating forks when browsing.
func SearchCategory(ctx context.Context, client *http.Client, apiURL, categoryID, query string, eligible []string, bench map[string]float64, limit int) ([]catalog.ModelFit, error) {
	apiURL, client, limit = normalizeArgs(apiURL, client, limit)
	raw, err := getJSON(ctx, client, categoryQueryURL(apiURL, categoryID, query))
	if err != nil {
		return nil, err
	}
	var items []apiModel
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode huggingface response: %w", err)
	}
	fits := filterLLMs(items, eligible, bench, limit, strings.TrimSpace(query) == "")
	enrichQ4Sizes(ctx, client, apiURL, fits)
	return fits, nil
}

func enrichQ4Sizes(ctx context.Context, client *http.Client, apiURL string, fits []catalog.ModelFit) {
	var wg sync.WaitGroup
	for i := range fits {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if full, err := FetchRepo(ctx, client, apiURL, fits[idx].Model.ID, fits[idx].BestGPU, nil); err == nil {
				fits[idx].Model.Q4Bytes = full.Model.Q4Bytes
			}
		}(i)
	}
	wg.Wait()
}

func normalizeArgs(apiURL string, client *http.Client, limit int) (string, *http.Client, int) {
	if apiURL == "" {
		apiURL = DefaultAPIURL
	}
	if client == nil {
		client = pqc.ClientHTTP("", "", 12*time.Second)
	}
	if limit <= 0 {
		limit = 12
	}
	return apiURL, client, limit
}

func getJSON(ctx context.Context, client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if tok := ResolveToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read huggingface: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("huggingface HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func filterLLMs(items []apiModel, eligible []string, bench map[string]float64, limit int, browse bool) []catalog.ModelFit {
	gpu := ""
	if len(eligible) > 0 {
		gpu = eligible[0]
	}
	seen := make(map[string]bool)
	var out []catalog.ModelFit
	for _, it := range items {
		if !isLLM(it) {
			continue
		}
		if browse {
			k := dedupeKey(it.ID)
			if isBrowseNoise(it) || seen[k] {
				continue
			}
			seen[k] = true
		}
		m := toCatalogModel(it)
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
	if tag != "" || it.GGUF == nil || it.GGUF.Total < 500_000_000 {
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
		PipelineTag: it.PipelineTag, Params: params,
		Downloads: it.Downloads, Likes: it.Likes,
	}
}
