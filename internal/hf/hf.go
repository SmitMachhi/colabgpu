// Package hf fetches live GGUF models directly from Hugging Face without caching or prebaked fallbacks.
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

const DefaultAPIURL = "https://huggingface.co/api/models"

type apiModel struct {
	ID        string `json:"id"`
	Downloads int    `json:"downloads"`
	Likes     int    `json:"likes"`
	GGUF      *struct {
		Total int64 `json:"total"`
	} `json:"gguf"`
}

// SearchGGUF queries live Hugging Face GGUF text-generation models sorted by downloads.
func SearchGGUF(ctx context.Context, client *http.Client, apiURL, query string, eligible []string, bench map[string]float64, limit int) ([]catalog.ModelFit, error) {
	if apiURL == "" {
		apiURL = DefaultAPIURL
	}
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	if limit <= 0 {
		limit = 12
	}
	fetchLimit := limit
	if fetchLimit < 20 {
		fetchLimit = 20
	}
	raw, err := fetchModelsJSON(ctx, client, apiURL, query, fetchLimit)
	if err != nil {
		return nil, err
	}
	var items []apiModel
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode huggingface response: %w", err)
	}
	return mapModels(items, eligible, bench, limit), nil
}

func fetchModelsJSON(ctx context.Context, client *http.Client, apiURL, query string, fetchLimit int) ([]byte, error) {
	u := fmt.Sprintf("%s?filter=gguf,text-generation&sort=downloads&direction=-1&limit=%d&expand[]=gguf&expand[]=downloads&expand[]=likes",
		strings.TrimRight(apiURL, "/"), fetchLimit)
	if t := strings.TrimSpace(query); t != "" {
		u += "&search=" + url.QueryEscape(t)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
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

func mapModels(items []apiModel, eligible []string, bench map[string]float64, limit int) []catalog.ModelFit {
	defaultGPU := ""
	if len(eligible) > 0 {
		defaultGPU = eligible[0]
	}
	var out []catalog.ModelFit
	for _, it := range items {
		var params int64
		if it.GGUF != nil {
			params = it.GGUF.Total
		}
		m := catalog.Model{
			ID:        it.ID,
			HFRepo:    it.ID,
			OllamaTag: "hf.co/" + it.ID,
			Params:    params,
			Downloads: it.Downloads,
			Likes:     it.Likes,
		}
		out = append(out, catalog.ModelFit{Model: m, BestGPU: defaultGPU, MeasuredTPS: bench[it.ID+"@"+defaultGPU]})
		if len(out) >= limit {
			break
		}
	}
	return out
}
