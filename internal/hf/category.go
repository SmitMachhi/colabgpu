// category.go discovers live trending Hugging Face model families and builds fork-browse queries.
package hf

import (
	"net/url"
	"path"
	"strings"
)

type Category struct {
	ID    string
	Label string
}

func eligibleHasG4(eligible []string) bool {
	for _, g := range eligible {
		if strings.EqualFold(g, "G4") || strings.EqualFold(g, "rtx6000") {
			return true
		}
	}
	return false
}

func hasBlackwell(eligible []string) bool {
	if len(eligible) == 0 {
		return true
	}
	for _, g := range eligible {
		if strings.EqualFold(g, "G4") || strings.EqualFold(g, "rtx6000") || strings.EqualFold(g, "auto") {
			return true
		}
	}
	return false
}

func isNinferID(id string) bool {
	s := strings.TrimSpace(id)
	if s == "" {
		return false
	}
	low := strings.ToLower(path.Base(s))
	return strings.HasSuffix(low, "-ninfer") || strings.Contains(low, "-ninfer-") || strings.Contains(low, "_ninfer") || strings.HasPrefix(low, "ninfer-")
}

// Categories returns the initial live Hugging Face Trending tab before families resolve.
func Categories() []Category { return []Category{{ID: "trending", Label: "Trending"}} }

func categoryQueryURL(apiURL, categoryID, query string) string {
	base := strings.TrimRight(apiURL, "/") + "?direction=-1&expand[]=gguf&expand[]=downloads&expand[]=likes&expand[]=pipeline_tag"
	if q := strings.TrimSpace(query); q != "" {
		return base + "&limit=50&filter=gguf&sort=trendingScore&search=" + url.QueryEscape(q)
	}
	if fam, ok := strings.CutPrefix(strings.TrimSpace(categoryID), "family:"); ok && fam != "" {
		return base + "&limit=50&filter=gguf&sort=trendingScore&search=" + url.QueryEscape(fam)
	}
	return base + "&limit=100&filter=gguf&sort=trendingScore"
}

func ninferQueryURL(apiURL, categoryID, query string) string {
	term := strings.TrimSpace(query)
	if term == "" {
		if categoryID == "trending" {
			term = "-NInfer"
		} else if fam, ok := strings.CutPrefix(strings.TrimSpace(categoryID), "family:"); ok && fam != "" {
			term = fam + " NInfer"
		}
	}
	if term == "" {
		return ""
	}
	return strings.TrimRight(apiURL, "/") + "?direction=-1&limit=15&sort=trendingScore&expand[]=gguf&expand[]=downloads&expand[]=likes&expand[]=pipeline_tag&search=" + url.QueryEscape(term)
}

func extractTrendingFamilies(items []apiModel, maxFamilies int) []Category {
	if maxFamilies <= 0 {
		return nil
	}
	counts := map[string]int{}
	labels := map[string]string{}
	var order []string
	for _, it := range items {
		if !isLLM(it) || isAdapterOrEmpty(it) {
			continue
		}
		fam := extractFamilyName(it.ID)
		if fam == "" {
			continue
		}
		k := strings.ToLower(fam)
		if counts[k] == 0 {
			labels[k] = fam
			order = append(order, k)
		}
		counts[k]++
	}
	return pickTopFamilies(order, counts, labels, maxFamilies)
}

func pickTopFamilies(order []string, counts map[string]int, labels map[string]string, maxFamilies int) []Category {
	var out []Category
	used := map[string]bool{}
	for _, minCount := range []int{2, 1} {
		for _, k := range order {
			if len(out) >= maxFamilies {
				return out
			}
			if used[k] || counts[k] < minCount {
				continue
			}
			used[k] = true
			out = append(out, Category{ID: "family:" + labels[k], Label: labels[k]})
		}
	}
	return out
}

func extractFamilyName(repoID string) string {
	name := strings.TrimSpace(repoID)
	if i := strings.Index(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	for _, p := range []string{"nvidia-", "huihui-", "ternary-", "looped-", "meta-", "google-", "mistralai-"} {
		if len(name) > len(p)+2 && strings.HasPrefix(strings.ToLower(name), p) {
			name = name[len(p):]
			break
		}
	}
	if strings.HasPrefix(strings.ToLower(name), "medgemma") {
		name = name[3:]
	}
	end := 0
	for end < len(name) && ((name[end] >= 'A' && name[end] <= 'Z') || (name[end] >= 'a' && name[end] <= 'z')) {
		end++
	}
	tok := name[:end]
	if len(tok) < 2 || skipFamilyToken[strings.ToLower(tok)] {
		return ""
	}
	if tok == strings.ToLower(tok) {
		return strings.ToUpper(tok[:1]) + tok[1:]
	}
	return tok
}

var skipFamilyToken = map[string]bool{
	"gguf": true, "the": true, "my": true, "test": true, "fine": true,
	"chat": true, "model": true, "base": true, "instruct": true, "lora": true, "open": true,
}

func isAdapterOrEmpty(it apiModel) bool {
	if it.Downloads <= 0 {
		return true
	}
	low := strings.ToLower(it.ID)
	return strings.Contains(low, "-lora") || strings.Contains(low, "_lora") || strings.Contains(low, "adapter") || strings.Contains(low, "ngram-table")
}

func isBrowseNoise(it apiModel) bool {
	if isAdapterOrEmpty(it) {
		return true
	}
	low := strings.ToLower(it.ID)
	for _, k := range []string{"abliterated", "uncensored", "obliterated", "heretic"} {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

func dedupeKey(repoID string) string {
	name := strings.ToLower(strings.TrimSpace(repoID))
	if i := strings.Index(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	suffixes := []string{"-gguf", "-mtp", "-ud", "-gsq-rco", "-strata", "-q4_k_m", "-q8_0", "-q6_k", "-q4"}
	for changed := true; changed; {
		changed = false
		for _, s := range suffixes {
			if strings.HasSuffix(name, s) {
				name = strings.TrimSuffix(name, s)
				changed = true
			}
		}
	}
	return name
}
