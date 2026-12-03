// probe.go discovers per-user eligible Colab GPUs and caches them locally for 24 hours.
package colab

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const gpuCacheTTL = 24 * time.Hour

type gpuCache struct {
	Tier      string    `json:"tier"`
	GPUs      []string  `json:"gpus"`
	CheckedAt time.Time `json:"checked_at"`
}

// DefaultGPUCachePath returns the 24h per-user GPU cache file under UserConfigDir/colabllm.
func DefaultGPUCachePath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "colabllm", "gpus-cache.json")
}

// DiscoverGPUs returns the account's verified eligible GPUs (from usage, 24h cache, or quick probe).
func (c *Client) DiscoverGPUs(ctx context.Context, st AccountStatus, cachePath string, refresh bool) ([]string, bool) {
	if len(st.EligibleGPUs) > 0 {
		return st.EligibleGPUs, false
	}
	if st.Balance <= 0 {
		return []string{"T4"}, false
	}
	if !refresh && cachePath != "" {
		if cached, ok := readGPUCache(cachePath, st.Tier); ok {
			return cached, true
		}
	}
	var found []string
	for _, code := range []string{"G4", "H100", "A100", "L4", "T4"} {
		if probeOneGPU(ctx, c, code) {
			found = append(found, code)
		}
	}
	if len(found) > 0 && cachePath != "" {
		_ = writeGPUCache(cachePath, st.Tier, found)
	}
	return found, false
}

func probeOneGPU(ctx context.Context, c *Client, code string) bool {
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := c.NewSession(pctx, "colabllm-probe", code); err != nil {
		return false
	}
	sctx, scancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer scancel()
	_ = c.StopSession(sctx, "colabllm-probe")
	return true
}

func readGPUCache(path, tier string) ([]string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var gc gpuCache
	if json.Unmarshal(raw, &gc) != nil || gc.Tier != tier || len(gc.GPUs) == 0 {
		return nil, false
	}
	if time.Since(gc.CheckedAt) > gpuCacheTTL {
		return nil, false
	}
	return gc.GPUs, true
}

func writeGPUCache(path, tier string, gpus []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(gpuCache{Tier: tier, GPUs: gpus, CheckedAt: time.Now()})
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0600)
}
