// repo.go resolves pasted Hugging Face URLs and fetches per-file Q4 GGUF sizes.
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

var shardRe = regexp.MustCompile(`(?i)-\d{5}-of-\d{5}\.gguf$`)

// FetchRepo resolves a pasted Hugging Face URL or org/repo via live API metadata and GGUF sizes.
func FetchRepo(ctx context.Context, client *http.Client, apiURL, rawInput, gpu string, bench map[string]float64) (catalog.ModelFit, error) {
	apiURL, client, _ = normalizeArgs(apiURL, client, 1)
	repo, _ := SplitRepoQuant(NormalizeRepoInput(rawInput))
	if !strings.Contains(repo, "/") {
		return catalog.ModelFit{}, fmt.Errorf("expected org/repo or Hugging Face URL, got %q", rawInput)
	}
	raw, err := getJSON(ctx, client, strings.TrimRight(apiURL, "/")+"/"+repo+"?blobs=true")
	if err != nil {
		return catalog.ModelFit{}, err
	}
	var it apiModel
	if err := json.Unmarshal(raw, &it); err != nil {
		return catalog.ModelFit{}, fmt.Errorf("decode huggingface repo: %w", err)
	}
	if it.ID == "" {
		it.ID = repo
	}
	m := toCatalogModel(it)
	m.Q4Bytes = smallestQ4Bytes(it)
	return catalog.ModelFit{Model: m, BestGPU: gpu, MeasuredTPS: bench[it.ID+"@"+gpu]}, nil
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

func smallestQ4Bytes(it apiModel) int64 {
	groups := make(map[string]int64)
	for _, s := range it.Siblings {
		low := strings.ToLower(s.RFilename)
		if !strings.HasSuffix(low, ".gguf") || s.Size <= 0 || isAuxGGUF(low) {
			continue
		}
		key := shardRe.ReplaceAllString(s.RFilename, "")
		groups[key] += s.Size
	}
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

func isAuxGGUF(low string) bool {
	for _, skip := range []string{"mmproj", "imatrix", "/mtp", "mtp-", "draft", "vocab"} {
		if strings.Contains(low, skip) {
			return true
		}
	}
	return false
}
