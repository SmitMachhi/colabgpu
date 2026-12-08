// client.go handles Hugging Face API authentication, JSON requests, and concurrent Q4 size lookups.
package hf

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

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
