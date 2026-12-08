// cmd_tui_preview.go resolves live HF quant metadata and runs the pre-deploy hardware fit preview.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type previewResult struct {
	est       catalog.PerfEstimate
	art       hf.ArtifactInfo
	targetGPU string
	gated     bool
	err       error
}

type previewOutcome struct {
	deploy     bool
	pickedGPU  string
	pickedRT   string
	ctxLen     int
	searchGGUF string
	quit       bool
	errMsg     string
}

func resolveAndPreviewModel(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, rawModel string, pf *previewPrefetcher) previewOutcome {
	changedGPU := false
	ctxLen := 0
	for {
		pr := lookupOrFetchPreview(ctx, out, sum, rawModel, pf)
		if pr.err != nil {
			return previewOutcome{errMsg: pr.err.Error()}
		}
		if pr.art.IsNinfer && !strings.EqualFold(pr.targetGPU, "G4") {
			hasG4 := hasGPUCode(sum.EligibleGPUs, "G4")
			switch tui.PickNonG4NinferSheet(f, out, pr.est.ModelID, pr.targetGPU, hasG4) {
			case tui.TurboSwitchG4:
				if !hasG4 {
					return previewOutcome{}
				}
				sum.SelectedGPU, changedGPU = "G4", true
				continue
			case tui.TurboSearchGGUF:
				return previewOutcome{searchGGUF: ninferBaseSearchQuery(pr.est.ModelID)}
			case tui.TurboQuit:
				return previewOutcome{quit: true}
			default:
				return previewOutcome{}
			}
		}
		act, pickedCtx := tui.ConfirmModelPreview(f, out, sum, pr.est, ctxLen)
		ctxLen = pickedCtx
		switch act {
		case tui.PreviewDeploy:
			gpuOut := ""
			if changedGPU || (pr.art.IsNinfer && (sum.SelectedGPU == "" || strings.EqualFold(sum.SelectedGPU, "auto"))) {
				gpuOut = pr.targetGPU
			}
			return previewOutcome{deploy: true, pickedGPU: gpuOut, ctxLen: ctxLen}
		case tui.PreviewPickGPU:
			c, cancel, perr := tui.PickGPU(f, out, sum, 0, "Pick hardware for "+pr.est.ModelID, nil)
			if perr == nil && !cancel {
				sum.SelectedGPU, changedGPU = c.GPU, true
				if c.RuntimeName != "" {
					return previewOutcome{deploy: true, pickedGPU: c.GPU, pickedRT: c.RuntimeName, ctxLen: ctxLen}
				}
			}
		case tui.PreviewEditModel:
			return previewOutcome{}
		case tui.PreviewQuit:
			return previewOutcome{quit: true}
		}
	}
}

func lookupOrFetchPreview(ctx context.Context, out io.Writer, sum tui.ComputeSummary, rawModel string, pf *previewPrefetcher) previewResult {
	if pf != nil {
		if cached, ok := pf.Get(rawModel + "@" + sum.SelectedGPU); ok {
			return cached
		}
	}
	ch := make(chan previewResult, 1)
	go func() { ch <- resolveArtifactPreview(ctx, sum, rawModel) }()
	return waitWithSpinner(out, "Analyzing hardware fit", "Fetching artifact metadata for "+rawModel+"...", ch)
}

func resolveArtifactPreview(ctx context.Context, sum tui.ComputeSummary, rawModel string) previewResult {
	client, bench := auth.NewHTTPClient(12*time.Second), catalog.LoadBench(benchPath())
	fit, art, targetGPU, err := hf.ResolveArtifact(ctx, client, hf.DefaultAPIURL, rawModel, sum.SelectedGPU, sum.EligibleGPUs, bench)
	if err != nil {
		return previewResult{err: err}
	}
	if art.Bytes <= 0 {
		return previewResult{err: fmt.Errorf("no deployable weights found in %s", fit.Model.ID)}
	}
	if fit.Model.Gated && hf.ResolveToken() == "" {
		return previewResult{gated: true, err: fmt.Errorf("%s is gated — accept terms on Hugging Face & set HF_TOKEN", fit.Model.ID)}
	}
	gpuArg := sum.SelectedGPU
	autoNinfer := art.IsNinfer && (gpuArg == "" || strings.EqualFold(gpuArg, "auto")) && hasGPUCode(sum.EligibleGPUs, "G4")
	if autoNinfer {
		targetGPU, gpuArg = "G4", "G4"
	}
	est := catalog.EstimatePerf(fit.Model, gpuArg, sum.EligibleGPUs, art.QuantLabel, art.Bytes, bench[fit.Model.ID+"@"+targetGPU])
	if autoNinfer {
		est.AutoPicked = true
	}
	est.IsNinfer, est.Vision, est.MaxParallel = art.IsNinfer, art.Vision, defaultMaxParallel(art.IsNinfer, targetGPU)
	return previewResult{est: est, art: art, targetGPU: targetGPU}
}

func cloneWithBench(src []catalog.ModelFit, sum tui.ComputeSummary) []catalog.ModelFit {
	hasG4 := hasGPUCode(sum.EligibleGPUs, "G4")
	allowNinfer := hasG4 && (sum.SelectedGPU == "" || strings.EqualFold(sum.SelectedGPU, "auto") || strings.EqualFold(catalog.NormalizeGPUCode(sum.SelectedGPU), "G4"))
	out := make([]catalog.ModelFit, 0, len(src))
	for _, f := range src {
		if f.Model.IsNinfer && !allowNinfer {
			continue
		}
		out = append(out, f)
	}
	gpu := sum.SelectedGPU
	if (gpu == "" || strings.EqualFold(gpu, "auto")) && len(sum.EligibleGPUs) > 0 {
		gpu = sum.EligibleGPUs[0]
	}
	if gpu != "" {
		applyBenchGPU(out, gpu)
	}
	return out
}
