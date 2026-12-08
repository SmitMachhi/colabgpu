// artifact.go resolves live Hugging Face model artifacts (.ninfer vs .gguf + mmproj + manifest).
package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

type ArtifactInfo struct {
	Repo       string
	Files      []string
	MMProj     string
	Bytes      int64
	QuantLabel string
	Vision     bool
	IsNinfer   bool
	Spec       string
	DraftToks  int
}

// ResolveArtifact inspects live HF metadata and selects matching artifacts (.ninfer or .gguf + mmproj).
func ResolveArtifact(ctx context.Context, client *http.Client, apiURL, rawInput, gpuMode string, eligible []string, bench map[string]float64) (catalog.ModelFit, ArtifactInfo, string, error) {
	apiURL, client, _ = normalizeArgs(apiURL, client, 1)
	repo, qFilter := SplitRepoQuant(NormalizeRepoInput(rawInput))
	if !strings.Contains(repo, "/") {
		return catalog.ModelFit{}, ArtifactInfo{}, "", fmt.Errorf("expected org/repo or Hugging Face URL, got %q", rawInput)
	}
	raw, err := getJSON(ctx, client, strings.TrimRight(apiURL, "/")+"/"+repo+"?blobs=true")
	if err != nil {
		return catalog.ModelFit{}, ArtifactInfo{}, "", err
	}
	var it apiModel
	if err := json.Unmarshal(raw, &it); err != nil {
		return catalog.ModelFit{}, ArtifactInfo{}, "", fmt.Errorf("decode huggingface repo: %w", err)
	}
	if it.ID == "" {
		it.ID = repo
	}
	m := toCatalogModel(it)
	ninferFiles, ninferBytes, hasManifest := collectNinferFiles(it.Siblings)
	if len(ninferFiles) > 0 {
		m.Q4Bytes = ninferBytes
		targetGPU := pickTargetGPU(gpuMode, eligible, m.Q4Bytes)
		art := ArtifactInfo{Repo: it.ID, Files: ninferFiles, Bytes: ninferBytes, QuantLabel: "NInfer", IsNinfer: true}
		if hasManifest {
			enrichFromManifest(ctx, client, apiURL, it.ID, &art)
		}
		fit := catalog.ModelFit{Model: m, BestGPU: targetGPU, MeasuredTPS: bench[it.ID+"@"+targetGPU]}
		return fit, art, targetGPU, nil
	}
	m.Q4Bytes = smallestQ4Bytes(it)
	targetGPU := pickTargetGPU(gpuMode, eligible, m.Q4Bytes)
	vramBytes := int64(catalog.ChipVRAMGB(targetGPU)) * 1_000_000_000
	qLabel, files, totalBytes := pickGGUFFiles(it, qFilter, vramBytes)
	mmproj := pickMMProj(it.Siblings)
	vision := mmproj != "" || strings.EqualFold(it.PipelineTag, "image-text-to-text")
	art := ArtifactInfo{Repo: it.ID, Files: files, MMProj: mmproj, Bytes: totalBytes, QuantLabel: qLabel, Vision: vision}
	fit := catalog.ModelFit{Model: m, BestGPU: targetGPU, MeasuredTPS: bench[it.ID+"@"+targetGPU]}
	return fit, art, targetGPU, nil
}

func pickTargetGPU(gpuMode string, eligible []string, needBytes int64) string {
	g := catalog.NormalizeGPUCode(gpuMode)
	if g == "" || strings.EqualFold(g, "auto") {
		if ordered := catalog.OrderGPUsForModel(eligible, needBytes); len(ordered) > 0 {
			return ordered[0]
		}
	}
	return g
}

func collectNinferFiles(siblings []apiSibling) ([]string, int64, bool) {
	var primary, parts []string
	var total int64
	hasManifest := false
	for _, s := range siblings {
		low := strings.ToLower(s.RFilename)
		if low == "artifact-manifest.json" {
			hasManifest = true
		}
		if s.Size <= 0 {
			continue
		}
		switch {
		case strings.HasSuffix(low, ".ninfer"):
			primary = append(primary, s.RFilename)
			total += s.Size
		case strings.Contains(low, ".ninfer.") || strings.Contains(low, ".ninfer-"):
			parts = append(parts, s.RFilename)
			total += s.Size
		}
	}
	sort.Strings(primary)
	sort.Strings(parts)
	return append(primary, parts...), total, hasManifest
}

func enrichFromManifest(ctx context.Context, client *http.Client, apiURL, repo string, art *ArtifactInfo) {
	hfBase := strings.TrimSuffix(strings.TrimRight(apiURL, "/"), "/api/models")
	raw, err := getJSON(ctx, client, hfBase+"/"+repo+"/raw/main/artifact-manifest.json")
	if err != nil {
		return
	}
	var m struct {
		Sources map[string]any `json:"sources"`
		Conv    struct {
			Details map[string]any `json:"recipe_details"`
		} `json:"conversion"`
		Runtime struct {
			DFlash2 struct {
				Rec int `json:"recommended"`
			} `json:"dflash2_draft_tokens"`
			MTP struct {
				Rec int `json:"recommended"`
			} `json:"mtp_draft_tokens"`
		} `json:"runtime"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	if _, ok := m.Conv.Details["vision"]; ok {
		art.Vision = true
	}
	if _, ok := m.Sources["dflash2"]; ok || m.Runtime.DFlash2.Rec > 0 {
		art.Spec, art.DraftToks = "dflash2", m.Runtime.DFlash2.Rec
	} else if m.Runtime.MTP.Rec > 0 {
		art.Spec, art.DraftToks = "mtp", m.Runtime.MTP.Rec
	}
}

func pickGGUFFiles(it apiModel, qFilter string, vramBytes int64) (string, []string, int64) {
	label, bytes := pickGroupForVRAM(it, qFilter, vramBytes)
	groups := collectGGUFGroups(it, qFilter)
	var chosenKey string
	for k, sz := range groups {
		if sz == bytes && (qFilter == "" || strings.Contains(strings.ToLower(k), strings.ToLower(qFilter))) {
			chosenKey = k
			break
		}
	}
	var files []string
	for _, s := range it.Siblings {
		if s.Size > 0 && strings.HasSuffix(strings.ToLower(s.RFilename), ".gguf") && !isAuxGGUF(strings.ToLower(s.RFilename)) {
			if shardRe.ReplaceAllString(s.RFilename, "") == chosenKey {
				files = append(files, s.RFilename)
			}
		}
	}
	sort.Strings(files)
	return label, files, bytes
}

func pickMMProj(siblings []apiSibling) string {
	var hits []string
	for _, s := range siblings {
		low := strings.ToLower(s.RFilename)
		if s.Size > 0 && strings.HasSuffix(low, ".gguf") && strings.Contains(low, "mmproj") {
			hits = append(hits, s.RFilename)
		}
	}
	if len(hits) == 0 {
		return ""
	}
	sort.Strings(hits)
	for _, pref := range []string{"bf16", "f16", "q8_0"} {
		for _, h := range hits {
			if strings.Contains(strings.ToLower(h), pref) {
				return h
			}
		}
	}
	return hits[0]
}
