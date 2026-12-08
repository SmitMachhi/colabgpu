// repo.go resolves pasted Hugging Face URLs and fetches per-file Q4 GGUF sizes.
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

var (
	shardRe = regexp.MustCompile(`(?i)-\d{5}-of-\d{5}\.gguf$`)
	quantRe = regexp.MustCompile(`(?i)(I?Q[1-8]_[0-9A-Z_]+|BF16|F16|MXFP4)`)
)

// FetchRepo resolves a pasted Hugging Face URL or org/repo via live API metadata and GGUF sizes.
func FetchRepo(ctx context.Context, client *http.Client, apiURL, rawInput, gpu string, bench map[string]float64) (catalog.ModelFit, error) {
	fit, _, _, _, err := ResolveRepoForGPU(ctx, client, apiURL, rawInput, gpu, nil, bench)
	return fit, err
}

// ResolveRepoForGPU fetches live HF metadata once, resolves "auto" GPU, and picks the matching quant group.
func ResolveRepoForGPU(ctx context.Context, client *http.Client, apiURL, rawInput, gpuMode string, eligible []string, bench map[string]float64) (fit catalog.ModelFit, targetGPU, quantLabel string, quantBytes int64, err error) {
	apiURL, client, _ = normalizeArgs(apiURL, client, 1)
	repo, qFilter := SplitRepoQuant(NormalizeRepoInput(rawInput))
	if !strings.Contains(repo, "/") {
		return catalog.ModelFit{}, "", "", 0, fmt.Errorf("expected org/repo or Hugging Face URL, got %q", rawInput)
	}
	raw, err := getJSON(ctx, client, strings.TrimRight(apiURL, "/")+"/"+repo+"?blobs=true")
	if err != nil {
		return catalog.ModelFit{}, "", "", 0, err
	}
	var it apiModel
	if err := json.Unmarshal(raw, &it); err != nil {
		return catalog.ModelFit{}, "", "", 0, fmt.Errorf("decode huggingface repo: %w", err)
	}
	if it.ID == "" {
		it.ID = repo
	}
	m := toCatalogModel(it)
	m.Q4Bytes = smallestQ4Bytes(it)
	if m.Q4Bytes == 0 && m.IsNinfer {
		_, m.Q4Bytes, _ = collectNinferFiles(it.Siblings)
	}
	targetGPU = catalog.NormalizeGPUCode(gpuMode)
	if targetGPU == "" || strings.EqualFold(targetGPU, "auto") {
		if ordered := catalog.OrderGPUsForModel(eligible, m.Q4Bytes); len(ordered) > 0 {
			targetGPU = ordered[0]
		}
	}
	vramBytes := int64(catalog.ChipVRAMGB(targetGPU)) * 1_000_000_000
	quantLabel, quantBytes = pickGroupForVRAM(it, qFilter, vramBytes)
	fit = catalog.ModelFit{Model: m, BestGPU: targetGPU, MeasuredTPS: bench[it.ID+"@"+targetGPU]}
	return fit, targetGPU, quantLabel, quantBytes, nil
}

// NormalizeRepoInput turns any Hugging Face URL or hf.co/org/repo(:quant) into org/repo(:quant).
func NormalizeRepoInput(input string) string {
	s := strings.TrimSpace(strings.Trim(input, `"'`))
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	for _, p := range []string{"https://huggingface.co/", "http://huggingface.co/", "https://hf.co/", "http://hf.co/", "hf.co/"} {
		if strings.HasPrefix(strings.ToLower(s), p) {
			s = s[len(p):]
			break
		}
	}
	s = strings.Trim(s, "/")
	parts := strings.Split(s, "/")
	if len(parts) < 2 {
		return s
	}
	repo := parts[0] + "/" + parts[1]
	if len(parts) >= 5 && (parts[2] == "blob" || parts[2] == "resolve") {
		last := parts[len(parts)-1]
		if strings.HasSuffix(strings.ToLower(last), ".gguf") {
			return repo + ":" + shardRe.ReplaceAllString(last, "")
		}
	}
	return repo
}

// SplitRepoQuant separates an optional :quant filter suffix from an org/repo string.
func SplitRepoQuant(repoArg string) (string, string) {
	if i := strings.Index(repoArg, ":"); i > 0 {
		return repoArg[:i], repoArg[i+1:]
	}
	return repoArg, ""
}

func pickGroupForVRAM(it apiModel, qFilter string, vramBytes int64) (label string, bytes int64) {
	groups := collectGGUFGroups(it, qFilter)
	var fitK, q4K, bestK string
	for k, sz := range groups {
		if bestK == "" || sz < groups[bestK] {
			bestK = k
		}
		if vramBytes > 0 && float64(sz) <= float64(vramBytes)*0.80 && (fitK == "" || sz > groups[fitK]) {
			fitK = k
		}
		if strings.Contains(strings.ToLower(k), "q4") && (q4K == "" || sz < groups[q4K]) {
			q4K = k
		}
	}
	chosen := bestK
	if qFilter == "" && len(groups) > 1 {
		if fitK != "" {
			chosen = fitK
		} else if q4K != "" {
			chosen = q4K
		}
	}
	if chosen == "" {
		return "", 0
	}
	if q := quantRe.FindString(chosen); q != "" {
		return strings.ToUpper(q), groups[chosen]
	}
	if i := strings.LastIndex(chosen, "/"); i >= 0 {
		chosen = chosen[i+1:]
	}
	return chosen, groups[chosen]
}

func smallestQ4Bytes(it apiModel) int64 {
	groups := collectGGUFGroups(it, "")
	var best, q4Best int64
	for k, sz := range groups {
		if best == 0 || sz < best {
			best = sz
		}
		if strings.Contains(strings.ToLower(k), "q4") && (q4Best == 0 || sz < q4Best) {
			q4Best = sz
		}
	}
	if q4Best > 0 {
		return q4Best
	}
	return best
}

func collectGGUFGroups(it apiModel, qFilter string) map[string]int64 {
	groups := make(map[string]int64)
	qf := strings.ToLower(strings.TrimSpace(qFilter))
	for _, s := range it.Siblings {
		low := strings.ToLower(s.RFilename)
		if !strings.HasSuffix(low, ".gguf") || s.Size <= 0 || isAuxGGUF(low) || (qf != "" && !strings.Contains(low, qf)) {
			continue
		}
		groups[shardRe.ReplaceAllString(s.RFilename, "")] += s.Size
	}
	if qf == "" && len(groups) > 1 {
		var maxSz int64
		for _, sz := range groups {
			if sz > maxSz {
				maxSz = sz
			}
		}
		if maxSz >= 1_000_000_000 {
			for k, sz := range groups {
				if sz < maxSz/20 {
					delete(groups, k)
				}
			}
		}
	}
	return groups
}

func isAuxGGUF(low string) bool {
	skips := []string{
		"mmproj", "imatrix", "/mtp", "mtp-", "draft", "vocab",
		"-lora", "_lora", "lora.", "adapter", "cvector", "control-vector", "projector", "/speculative", "speculative-",
	}
	for _, skip := range skips {
		if strings.Contains(low, skip) {
			return true
		}
	}
	return false
}
