// hf.go fetches trending text-generation models from Hugging Face's public API.
// Honest limits: public API only; uncached queries require internet access.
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
)

const (
	DefaultAPIURL = "https://huggingface.co/api/models"
	cacheTTL      = 24 * time.Hour
)

// SafetensorsInfo holds parameter counts per dtype returned by Hugging Face.
type SafetensorsInfo struct {
	Parameters map[string]int64 `json:"parameters"`
	Total      int64            `json:"total"`
}

// GGUFInfo holds GGUF architecture, context length, and total file size metadata.
type GGUFInfo struct {
	Total         int64  `json:"total"`
	Architecture  string `json:"architecture"`
	ContextLength int    `json:"context_length"`
	TotalFileSize int64  `json:"totalFileSize"`
}

// Model mirrors the subset of Hugging Face model API fields used for matching.
type Model struct {
	ID            string           `json:"id"`
	Downloads     int              `json:"downloads"`
	TrendingScore float64          `json:"trendingScore"`
	Tags          []string         `json:"tags"`
	Safetensors   *SafetensorsInfo `json:"safetensors"`
	GGUF          *GGUFInfo        `json:"gguf"`
}

// DefaultCachePath returns the 24h cache path under UserConfigDir/colabllm.
func DefaultCachePath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "colabllm", "hf-cache.json")
}

// FetchModels loads trending Hugging Face text-generation models (or searches by query).
func FetchModels(ctx context.Context, client *http.Client, apiURL, query, cachePath string, limit int) ([]Model, error) {
	if apiURL == "" {
		apiURL = DefaultAPIURL
	}
	if limit <= 0 {
		limit = 40
	}
	query = strings.TrimSpace(query)
	if query != "" {
		return fetchRemote(ctx, client, buildURL(apiURL, query, "", limit))
	}
	if cachePath != "" {
		if models, ok := readCache(cachePath); ok {
			return models, nil
		}
	}
	models, err := fetchTwoSlices(ctx, client, apiURL, limit)
	if err != nil {
		return nil, err
	}
	if cachePath != "" {
		_ = writeCache(cachePath, models)
	}
	return models, nil
}

func fetchTwoSlices(ctx context.Context, client *http.Client, apiURL string, limit int) ([]Model, error) {
	gguf, err1 := fetchRemote(ctx, client, buildURL(apiURL, "", "gguf", limit))
	safe, err2 := fetchRemote(ctx, client, buildURL(apiURL, "", "safetensors", limit))
	if err1 != nil && err2 != nil {
		return nil, err1
	}
	return mergeModels(gguf, safe), nil
}

func mergeModels(a, b []Model) []Model {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]Model, 0, len(a)+len(b))
	for _, list := range [][]Model{a, b} {
		for _, m := range list {
			if m.ID != "" && !seen[m.ID] {
				seen[m.ID] = true
				out = append(out, m)
			}
		}
	}
	return out
}

func buildURL(apiURL, query, filter string, limit int) string {
	q := url.Values{
		"pipeline_tag": {"text-generation"},
		"sort":         {"trendingScore"},
		"limit":        {strconv.Itoa(limit)},
		"expand[]":     {"safetensors", "gguf", "downloads", "tags", "trendingScore"},
	}
	if filter != "" {
		q.Set("filter", filter)
	}
	if query != "" {
		q.Set("search", query)
	}
	sep := "?"
	if strings.Contains(apiURL, "?") {
		sep = "&"
	}
	return apiURL + sep + q.Encode()
}

func fetchRemote(ctx context.Context, client *http.Client, targetURL string) ([]Model, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "colabllm")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read Hugging Face response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Hugging Face HTTP %d", resp.StatusCode)
	}
	var models []Model
	if err := json.Unmarshal(body, &models); err != nil {
		return nil, fmt.Errorf("decode Hugging Face JSON: %w", err)
	}
	return models, nil
}

func readCache(path string) ([]Model, bool) {
	info, err := os.Stat(path)
	if err != nil || time.Since(info.ModTime()) > cacheTTL {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var models []Model
	if json.Unmarshal(raw, &models) != nil || len(models) == 0 {
		return nil, false
	}
	return models, true
}

func writeCache(path string, models []Model) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(models)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0600)
}
