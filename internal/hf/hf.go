// Package hf searches Hugging Face GGUF models and ranks them against eligible Colab GPUs.
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

const (
	DefaultAPIURL = "https://huggingface.co/api/models"
	cacheTTL      = 30 * time.Minute
)

type apiModel struct {
	ID        string `json:"id"`
	Downloads int    `json:"downloads"`
	Likes     int    `json:"likes"`
	GGUF      *struct {
		Total int64 `json:"total"`
	} `json:"gguf"`
}

// SearchGGUF queries Hugging Face GGUF text-generation repos matching eligible GPUs.
func SearchGGUF(ctx context.Context, client *http.Client, apiURL, query string, eligible []string, cachePath string, limit int) ([]catalog.ModelFit, error) {
	if apiURL == "" {
		apiURL = DefaultAPIURL
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if limit <= 0 {
		limit = 10
	}
	raw, err := loadOrFetch(ctx, client, apiURL, query, cachePath)
	if err != nil {
		return nil, err
	}
	var items []apiModel
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode huggingface response: %w", err)
	}
	return matchItems(items, eligible, limit), nil
}

func loadOrFetch(ctx context.Context, client *http.Client, apiURL, query, cachePath string) ([]byte, error) {
	if strings.TrimSpace(query) == "" && cachePath != "" {
		if b, ok := readFreshCache(cachePath); ok {
			return b, nil
		}
	}
	raw, err := fetchModelsJSON(ctx, client, apiURL, query)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(query) == "" && cachePath != "" {
		writeCache(cachePath, raw)
	}
	return raw, nil
}

func fetchModelsJSON(ctx context.Context, client *http.Client, apiURL, query string) ([]byte, error) {
	u := strings.TrimRight(apiURL, "/") + "?filter=gguf,text-generation&sort=downloads&direction=-1&limit=35&expand[]=gguf&expand[]=downloads&expand[]=likes"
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

func matchItems(items []apiModel, eligible []string, limit int) []catalog.ModelFit {
	avail := catalog.FittingGPUs(0, eligible)
	if len(avail) == 0 {
		return nil
	}
	maxVRAM := avail[0].VRAMGB
	var fits []catalog.ModelFit
	for _, it := range items {
		sizeGB := estimateSizeGB(it)
		need := int(sizeGB*1.15 + 1)
		if sizeGB < 1 || need > maxVRAM {
			continue
		}
		best, ok := pickBestGPU(need, avail)
		if !ok {
			continue
		}
		m := catalog.Model{
			ID: it.ID, Name: it.ID, HFRepo: it.ID, OllamaTag: "hf.co/" + it.ID,
			SizeGB: sizeGB, MinVRAMGB: need, ContextK: 32,
			Downloads: it.Downloads, Source: "hf",
			Note: fmt.Sprintf("%.1f GB GGUF", sizeGB),
		}
		fits = append(fits, catalog.ModelFit{Model: m, BestGPU: best, EstTPS: catalog.EstimateTPS(sizeGB, best)})
		if len(fits) >= limit {
			break
		}
	}
	return fits
}

func pickBestGPU(needVRAM int, avail []catalog.GPU) (catalog.GPU, bool) {
	var pick catalog.GPU
	found := false
	for _, g := range avail {
		if g.VRAMGB < needVRAM {
			continue
		}
		if !found {
			pick, found = g, true
			continue
		}
		if needVRAM < 24 {
			if g.VRAMGB < pick.VRAMGB || (g.VRAMGB == pick.VRAMGB && g.BandwidthGBs > pick.BandwidthGBs) {
				pick = g
			}
		} else if g.BandwidthGBs > pick.BandwidthGBs {
			pick = g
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

func readFreshCache(path string) ([]byte, bool) {
	info, err := os.Stat(path)
	if err != nil || time.Since(info.ModTime()) > cacheTTL {
		return nil, false
	}
	b, err := os.ReadFile(path)
	return b, err == nil && len(b) > 2
}

func writeCache(path string, raw []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0600)
}
