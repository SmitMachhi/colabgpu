// Package hf searches Hugging Face GGUF models and ranks them against eligible Colab GPUs.
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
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

// SearchGGUF queries Hugging Face for GGUF repos matching eligible GPUs, ranked best-to-worst fit.
func SearchGGUF(ctx context.Context, client *http.Client, apiURL, query string, eligible []string, limit int) ([]catalog.ModelFit, error) {
	if apiURL == "" {
		apiURL = DefaultAPIURL
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if limit <= 0 {
		limit = 8
	}
	raw, err := fetchModelsJSON(ctx, client, apiURL, query)
	if err != nil {
		return nil, err
	}
	var items []apiModel
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode huggingface response: %w", err)
	}
	return matchItems(items, eligible, limit), nil
}

func fetchModelsJSON(ctx context.Context, client *http.Client, apiURL, query string) ([]byte, error) {
	q := "gguf"
	if t := strings.TrimSpace(query); t != "" {
		q = t + " gguf"
	}
	u := fmt.Sprintf("%s?search=%s&sort=downloads&direction=-1&limit=30", strings.TrimRight(apiURL, "/"), url.QueryEscape(q))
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

func matchItems(items []apiModel, eligible []string, limit int) []catalog.ModelFit {
	var avail []catalog.GPU
	for _, code := range eligible {
		if g, ok := catalog.LookupGPU(code); ok {
			avail = append(avail, g)
		}
	}
	sort.Slice(avail, func(i, j int) bool { return avail[i].VRAMGB > avail[j].VRAMGB })
	if len(avail) == 0 {
		return nil
	}
	var fits []catalog.ModelFit
	for _, it := range items {
		sizeGB := estimateSizeGB(it)
		best, ok := pickBestGPU(sizeGB, avail)
		if !ok {
			continue
		}
		m := catalog.Model{
			ID: it.ID, Name: it.ID, HFRepo: it.ID,
			OllamaTag: "hf.co/" + it.ID, SizeGB: sizeGB,
			MinVRAMGB: int(sizeGB + 1), ContextK: 32,
			Note: fmt.Sprintf("%.1f GB GGUF", sizeGB),
		}
		fits = append(fits, catalog.ModelFit{Model: m, BestGPU: best, EstTPS: catalog.EstimateTPS(sizeGB, best)})
	}
	sort.SliceStable(fits, func(i, j int) bool { return fits[i].EstTPS > fits[j].EstTPS })
	if len(fits) > limit {
		return fits[:limit]
	}
	return fits
}

func pickBestGPU(sizeGB float64, sortedDesc []catalog.GPU) (catalog.GPU, bool) {
	need := int(sizeGB*1.15 + 1)
	var pick catalog.GPU
	found := false
	for _, g := range sortedDesc {
		if g.VRAMGB >= need && (!found || g.BandwidthGBs > pick.BandwidthGBs) {
			pick, found = g, true
		}
	}
	return pick, found
}

func estimateSizeGB(m apiModel) float64 {
	if m.GGUF != nil && m.GGUF.Total > 0 {
		return float64(m.GGUF.Total) * 0.55 / 1e9
	}
	low := strings.ToLower(m.ID)
	for _, tok := range strings.FieldsFunc(low, func(r rune) bool { return r == '-' || r == '_' || r == '/' }) {
		if strings.HasSuffix(tok, "b") && len(tok) <= 4 {
			if b, err := strconv.ParseFloat(strings.TrimSuffix(tok, "b"), 64); err == nil && b > 0 {
				return b * 0.65
			}
		}
	}
	return 8
}
