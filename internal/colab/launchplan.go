// launchplan.go: builds explicit EngineKind and LaunchPlan values for remote VM execution.
// Zero-value LaunchPlan is invalid; construct only via NewLaunchPlan.
package colab

import (
	"errors"
	"fmt"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

type EngineKind string

const (
	EngineLlama  EngineKind = "llama"
	EngineNinfer EngineKind = "ninfer"
)

type Artifact struct {
	Repo      string
	Files     []string
	MMProj    string
	Bytes     int64
	Vision    bool
	Spec      string
	DraftToks int
}

type LaunchPlan struct {
	Engine    EngineKind `json:"engine"`
	Repo      string     `json:"repo"`
	Files     []string   `json:"files,omitempty"`
	MMProj    string     `json:"mmproj,omitempty"`
	Bytes     int64      `json:"bytes,omitempty"`
	ModelID   string     `json:"model_id"`
	Ctx       int        `json:"ctx"`
	FixedCtx  bool       `json:"fixed_ctx,omitempty"`
	Parallel  int        `json:"parallel"`
	Vision    bool       `json:"vision,omitempty"`
	Spec      string     `json:"spec,omitempty"`
	DraftToks int        `json:"draft_tokens,omitempty"`
	BinURL    string     `json:"bin_url,omitempty"`
	BinSHA256 string     `json:"bin_sha256,omitempty"`
	HFBaseURL string     `json:"hf_base_url,omitempty"`
	GHBaseURL string     `json:"gh_base_url,omitempty"`
}

// EngineForFile maps a model artifact filename to its execution engine by extension.
func EngineForFile(name string) (EngineKind, bool) {
	low := strings.ToLower(strings.TrimSpace(name))
	if strings.HasSuffix(low, ".ninfer") || strings.Contains(low, ".ninfer.") || strings.Contains(low, ".ninfer-") {
		return EngineNinfer, true
	}
	if strings.HasSuffix(low, ".gguf") {
		return EngineLlama, true
	}
	return "", false
}

// NewLaunchPlan derives EngineKind from a, validates (engine, gpu, ctx), and computes parallel slots.
func NewLaunchPlan(a Artifact, gpu string, ctx int) (LaunchPlan, error) {
	repo := strings.TrimSpace(a.Repo)
	if repo == "" || len(a.Files) == 0 {
		return LaunchPlan{}, errors.New("launch plan: repo and artifact files required")
	}
	eng, ok := EngineForFile(a.Files[0])
	if !ok {
		return LaunchPlan{}, fmt.Errorf("launch plan: unsupported artifact format %q", a.Files[0])
	}
	normGPU := catalog.NormalizeGPUCode(gpu)
	if eng == EngineNinfer && normGPU != "" && !strings.EqualFold(normGPU, "auto") && !strings.EqualFold(normGPU, "G4") {
		return LaunchPlan{}, fmt.Errorf("ninfer requires RTX PRO 6000 (G4), got %s", catalog.ChipDisplayName(normGPU))
	}
	effCtx, fixed := ctx, ctx > 0
	if effCtx == 0 {
		effCtx = 131072
	}
	if effCtx < 8192 || effCtx > 524288 {
		return LaunchPlan{}, fmt.Errorf("launch plan: context %d out of bounds [8192, 524288]", effCtx)
	}
	modelID, _, _ := strings.Cut(repo, ":")
	parallel := computeParallel(eng, a.Bytes, normGPU, effCtx)
	return LaunchPlan{
		Engine: eng, Repo: repo, Files: append([]string(nil), a.Files...),
		MMProj: a.MMProj, Bytes: a.Bytes, ModelID: modelID,
		Ctx: effCtx, FixedCtx: fixed, Parallel: parallel,
		Vision: a.Vision || a.MMProj != "", Spec: a.Spec, DraftToks: a.DraftToks,
	}, nil
}

func computeParallel(eng EngineKind, modelBytes int64, gpu string, ctx int) int {
	if eng == EngineNinfer {
		return 12
	}
	vramGB := catalog.ChipVRAMGB(gpu)
	if vramGB <= 0 || modelBytes <= 0 {
		return 1
	}
	freeGB := float64(vramGB) - float64(modelBytes)/1e9 - 2.0
	kvPerSlotGB := float64(ctx) / 32768.0 * 3.0
	for _, n := range []int{4, 2} {
		if freeGB >= kvPerSlotGB*float64(n) {
			return n
		}
	}
	return 1
}
