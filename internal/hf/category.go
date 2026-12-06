// category.go defines live Hugging Face GGUF categories, browse noise filtering, and family deduplication.
package hf

import (
	"net/url"
	"strings"
)

type Category struct {
	ID    string
	Label string
}

// Categories returns the 5 live Hugging Face model categories shown in Step 2.
func Categories() []Category {
	return []Category{
		{ID: "trending", Label: "Trending"},
		{ID: "coding", Label: "Coding"},
		{ID: "reasoning", Label: "Reasoning"},
		{ID: "vision", Label: "Vision"},
		{ID: "chat", Label: "Chat"},
	}
}

func categoryQueryURL(apiURL, categoryID, query string) string {
	base := strings.TrimRight(apiURL, "/") + "?direction=-1&limit=50&expand[]=gguf&expand[]=downloads&expand[]=likes&expand[]=pipeline_tag"
	if q := strings.TrimSpace(query); q != "" {
		return base + "&filter=gguf&sort=downloads&search=" + url.QueryEscape(q)
	}
	switch strings.ToLower(strings.TrimSpace(categoryID)) {
	case "coding":
		return base + "&filter=gguf,code&sort=downloads"
	case "reasoning":
		return base + "&filter=gguf,reasoning&sort=downloads"
	case "vision":
		return base + "&filter=gguf&pipeline_tag=image-text-to-text&sort=downloads"
	case "chat":
		return base + "&filter=gguf&pipeline_tag=text-generation&sort=downloads"
	default:
		return base + "&filter=gguf&sort=trendingScore"
	}
}

func isBrowseNoise(it apiModel) bool {
	if it.Downloads <= 0 {
		return true
	}
	low := strings.ToLower(it.ID)
	for _, k := range []string{"abliterated", "uncensored", "obliterated", "heretic", "-lora", "_lora"} {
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
